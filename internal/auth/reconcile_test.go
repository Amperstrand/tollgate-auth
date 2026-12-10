package auth

import (
	"strings"
	"testing"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/fakeverity"
	"tollgate-auth/internal/testtoken"
)

// unconfirmedVerifier is a Verifier whose Redeem reports an unconfirmed
// redemption: the mint call may have moved funds but no receipt came back.
type unconfirmedVerifier struct {
	*fakeverity.FakeVerifier
}

func (u *unconfirmedVerifier) Redeem(tokenStr string) error {
	return &cashu.ReconcileError{
		TokenPrefix: tokenStr[:8],
		Reason:      "cdk-cli failed (exit status 1) without a receipt line",
	}
}

// A guest must never be told to retry an unconfirmed redemption: the proofs are
// spent, so a retry is refused as a replay and the customer pays twice for
// nothing. The reply must say so, and the log must carry the reconcilable
// correlation so an operator can recover the funds.
func TestProcessAuth_CashuUnconfirmedRedemption_DoNotRetry(t *testing.T) {
	fv := fakeverity.NewFakeVerifier()
	deps := &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   &unconfirmedVerifier{FakeVerifier: fv},
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
	}

	result := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:ff", "", "", "", "")

	if result.Accept {
		t.Fatal("an unconfirmed redemption must not be accepted")
	}
	if strings.Contains(result.ReplyMessage, "try again") {
		t.Fatalf("must not invite a retry on an unconfirmed redemption (replay will be refused): %q", result.ReplyMessage)
	}
	if !strings.Contains(result.LogMessage, "RECONCILE REQUIRED") {
		t.Fatalf("log must flag the case for reconciliation, got %q", result.LogMessage)
	}
	// The session must not be recorded as granted.
	if rec, found := deps.Sessions.Get("aa:bb:cc:dd:ee:ff"); found && deps.Sessions.IsActive(rec) {
		t.Fatal("no session may be granted for an unconfirmed redemption")
	}
}
