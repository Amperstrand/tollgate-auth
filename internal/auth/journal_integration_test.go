package auth

import (
	"errors"
	"testing"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/fakeverity"
	"tollgate-auth/internal/testtoken"
)

// journalledVerifier records what the auth path did around the money move, so a
// test can assert ORDERING: the intent must be on disk before the redeem, and
// resolved after it.
type journalledVerifier struct {
	*fakeverity.FakeVerifier
	journal    *cashu.Journal
	redeemErr  error
	redeemCall int
	// pendingAtRedeem is the number of pending intents observed *inside* Redeem.
	// It must be 1: the intent was persisted before the effect.
	pendingAtRedeem int
	sawPending      bool
}

func (v *journalledVerifier) Redeem(tokenStr string) error {
	v.redeemCall++
	if v.journal != nil {
		if p, err := v.journal.Pending(); err == nil {
			v.pendingAtRedeem = len(p)
			v.sawPending = len(p) > 0
		}
	}
	return v.redeemErr
}

// The intent must exist on disk BEFORE the redemption is attempted. If it is
// written afterwards, a crash between the two leaves no record at all — which is
// the exact loss the journal exists to prevent.
func TestProcessAuth_JournalBeginsBeforeRedeem(t *testing.T) {
	dir := t.TempDir()
	j, err := cashu.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	v := &journalledVerifier{FakeVerifier: fakeverity.NewFakeVerifier(), journal: j}
	deps := &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   v,
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
		Journal:    j,
	}

	result := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:ff", "", "", "", "")

	if !result.Accept {
		t.Fatalf("expected accept, got %q", result.ReplyMessage)
	}
	if !v.sawPending {
		t.Fatal("no pending intent existed during Redeem: the journal must be written BEFORE the money moves")
	}
	if v.pendingAtRedeem != 1 {
		t.Fatalf("pending intents during Redeem = %d, want exactly 1", v.pendingAtRedeem)
	}

	// After a successful grant, nothing may remain pending.
	pending, err := j.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("a granted intent must not remain pending: %+v", pending)
	}
}

// An unconfirmed redemption must leave the intent PENDING, not resolved: pending
// is the honest state for "money may have moved and we cannot tell", and it is
// what an operator reconciles against.
func TestProcessAuth_UnconfirmedLeavesIntentPending(t *testing.T) {
	dir := t.TempDir()
	j, _ := cashu.OpenJournal(dir)
	v := &journalledVerifier{
		FakeVerifier: fakeverity.NewFakeVerifier(),
		journal:      j,
		redeemErr:    &cashu.UnconfirmedRedemptionError{Reason: "cdk-cli failed without a receipt line"},
	}
	deps := &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   v,
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
		Journal:    j,
	}

	result := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:ff", "", "", "", "")
	if result.Accept {
		t.Fatal("unconfirmed redemption must not be accepted")
	}

	pending, err := j.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("an unconfirmed redemption must leave exactly one pending intent, got %d", len(pending))
	}
	if pending[0].State != cashu.IntentPending {
		t.Fatalf("state = %q, want pending", pending[0].State)
	}
}

// A clean refusal (already spent) means the mint never took the note, so the
// intent is abandoned and the customer may retry with their token.
func TestProcessAuth_CleanRefusalAbandonsIntent(t *testing.T) {
	dir := t.TempDir()
	j, _ := cashu.OpenJournal(dir)
	v := &journalledVerifier{
		FakeVerifier: fakeverity.NewFakeVerifier(),
		journal:      j,
		redeemErr:    errors.New("cdk-cli receive: token already spent (skipped 8)"),
	}
	deps := &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   v,
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
		Journal:    j,
	}

	ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:ff", "", "", "", "")

	pending, _ := j.Pending()
	if len(pending) != 0 {
		t.Fatalf("a cleanly refused token did not move funds; its intent must not stay pending: %+v", pending)
	}
}

// With no journal configured the auth path must still work — the journal is an
// added safety net, not a new hard dependency for existing deployments.
func TestProcessAuth_WorksWithoutJournal(t *testing.T) {
	deps := &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   fakeverity.NewFakeVerifier(),
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
	}
	result := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:ff", "", "", "", "")
	if !result.Accept {
		t.Fatalf("auth must work without a journal configured: %q", result.ReplyMessage)
	}
}
