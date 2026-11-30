package auth

import (
	"strings"
	"testing"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/fakeverity"
	"tollgate-auth/internal/testtoken"
)

// processCashu priced EVERY unit at Amount * RateSecPerSat seconds. The OCPI
// path mints `--unit eur` (internal/ocpi/buy.go:119), so a 2-EUR token was
// granted 20 seconds of RADIUS access — the unit was silently reinterpreted as
// sats. The module explicitly refuses unknown units; so must we.

func cashuDeps(t *testing.T, unit string, amount int) *Dependencies {
	t.Helper()
	fv := fakeverity.NewFakeVerifier()
	fv.DecodeResult = &cashu.TokenData{
		Mint:   testtoken.TestMint,
		Unit:   unit,
		Amount: amount,
	}
	fv.CheckStateResult = cashu.StateUnspent
	return &Dependencies{
		Sessions:   &SessionStore{Dir: t.TempDir()},
		Verifier:   fv,
		OperatorID: "test-operator",
		HMACKey:    []byte("test-hmac-key-16bytes!"),
		AuthMode:   "local",
	}
}

func TestProcessCashu_RefusesUnknownUnit_EUR(t *testing.T) {
	deps := cashuDeps(t, "eur", 2)
	res := ProcessAuth(deps, testtoken.V4Token(2), "aa:bb:cc:dd:ee:01", "", "", "", "")
	if res.Accept {
		t.Fatalf("an EUR token must not be granted RADIUS time as if it were sats; got Accept=%v msg=%q", res.Accept, res.ReplyMessage)
	}
	if !strings.Contains(strings.ToLower(res.ReplyMessage), "unit") {
		t.Fatalf("rejection should name the unit problem, got %q", res.ReplyMessage)
	}
	// And nothing may be redeemed: we must reject BEFORE spending the proofs.
	if fv, ok := deps.Verifier.(*fakeverity.FakeVerifier); ok && fv.RedeemCalled != 0 {
		t.Fatalf("Redeem was called %d times for an unacceptable unit — proofs would be spent on a rejected credential", fv.RedeemCalled)
	}
}

func TestProcessCashu_RefusesUnknownUnit_Empty(t *testing.T) {
	deps := cashuDeps(t, "", 8)
	res := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:02", "", "", "", "")
	if res.Accept {
		t.Fatal("an empty unit must be refused, not priced as sats")
	}
}

func TestProcessCashu_AcceptsSat(t *testing.T) {
	deps := cashuDeps(t, "sat", 8)
	res := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:03", "", "", "", "")
	if !res.Accept {
		t.Fatalf("sat token must be accepted, got %q", res.ReplyMessage)
	}
	want := 8 * RateSecPerSat
	if res.SessionTimeout != want {
		t.Fatalf("SessionTimeout = %d, want %d (%d sat * %d s/sat)", res.SessionTimeout, want, 8, RateSecPerSat)
	}
}

func TestProcessCashu_UnitCaseInsensitiveSat(t *testing.T) {
	deps := cashuDeps(t, "SAT", 8)
	res := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:04", "", "", "", "")
	if !res.Accept {
		t.Fatalf("unit matching should be case-insensitive (mints are inconsistent), got %q", res.ReplyMessage)
	}
}

func TestProcessCashu_SessionRecordKeepsUnit(t *testing.T) {
	deps := cashuDeps(t, "sat", 8)
	ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:05", "", "", "", "")
	rec, ok := deps.Sessions.Get("aa:bb:cc:dd:ee:05")
	if !ok {
		t.Fatal("session not persisted for an accepted sat token")
	}
	if rec.Unit != "sat" {
		t.Fatalf("persisted unit = %q, want sat", rec.Unit)
	}
}

// The allowlist must be an explicit, testable set — not a bare == "sat" that
// would silently accept a typo'd variant forever.
func TestAcceptedCashuUnits_IsExplicit(t *testing.T) {
	if len(AcceptedCashuUnits) == 0 {
		t.Fatal("AcceptedCashuUnits is empty — every token would be refused")
	}
	for _, u := range AcceptedCashuUnits {
		if u != strings.ToLower(u) {
			t.Fatalf("allowlist entry %q is not lowercase; the lookup lowercases input so this entry can never match", u)
		}
	}
}
