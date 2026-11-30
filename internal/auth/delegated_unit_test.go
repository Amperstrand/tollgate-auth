package auth

import (
	"strings"
	"testing"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/fakeverity"
	"tollgate-auth/internal/testtoken"
)

// processCashuDelegated had the same missing unit guard as processCashu. It
// never priced via RateSecPerSat — the server sends AllotmentMs — but it still
// recorded an EUR-denominated Amount as if it were sats, and let an
// unresolvable unit reach Bootstrap, which spends the token.

func delegatedDeps(t *testing.T, unit string, amount int) *Dependencies {
	t.Helper()
	fv := fakeverity.NewFakeVerifier()
	fv.DecodeResult = &cashu.TokenData{
		Mint:   testtoken.TestMint,
		Unit:   unit,
		Amount: amount,
	}
	return &Dependencies{
		Sessions:     &SessionStore{Dir: t.TempDir()},
		Verifier:     fv,
		Bootstrapper: fakeverity.NewFakeBootstrapper(),
		OperatorID:   "test-operator",
		HMACKey:      []byte("test-hmac-key-16bytes!"),
		AuthMode:     "delegated",
		SessiondURL:  "http://127.0.0.1:1",
	}
}

func TestProcessCashuDelegated_RefusesEUR(t *testing.T) {
	deps := delegatedDeps(t, "eur", 2)
	res := ProcessAuth(deps, testtoken.V4Token(2), "aa:bb:cc:dd:ee:11", "", "", "", "")
	if res.Accept {
		t.Fatalf("an EUR token must not be accepted in delegated mode; got msg=%q", res.ReplyMessage)
	}
	if !strings.Contains(strings.ToLower(res.ReplyMessage), "unit") {
		t.Fatalf("rejection should name the unit problem, got %q", res.ReplyMessage)
	}
	if fv, ok := deps.Verifier.(*fakeverity.FakeVerifier); ok && fv.RedeemCalled != 0 {
		t.Fatalf("Redeem called %d times for a rejected unit", fv.RedeemCalled)
	}
}

func TestProcessCashuDelegated_RefusesEmptyUnit(t *testing.T) {
	deps := delegatedDeps(t, "", 8)
	res := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:12", "", "", "", "")
	if res.Accept {
		t.Fatal("empty unit must be refused in delegated mode")
	}
}

func TestProcessCashuDelegated_AcceptsSat(t *testing.T) {
	deps := delegatedDeps(t, "sat", 8)
	res := ProcessAuth(deps, testtoken.V4Token(8), "aa:bb:cc:dd:ee:13", "", "", "", "")
	if !res.Accept {
		t.Fatalf("sat token must be accepted in delegated mode, got %q", res.ReplyMessage)
	}
}
