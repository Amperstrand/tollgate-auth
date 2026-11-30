package main

import (
	"strings"
	"testing"

	"tollgate-auth/internal/cashu"
	"tollgate-auth/internal/testtoken"
)

// processSSHLocal priced every token at Amount * RateSecPerSat seconds without
// inspecting tokenData.Unit — the same defect as the RADIUS local path, in a
// separate binary. An EUR token would be granted sats-denominated time.

func sshDepsForUnit(t *testing.T, unit string, amount int) *SSHDependencies {
	t.Helper()
	deps, fv, _ := setupTestSSHDeps(t)
	fv.DecodeResult = &cashu.TokenData{
		Mint:   testtoken.TestMint,
		Unit:   unit,
		Amount: amount,
	}
	return deps
}

func TestProcessSSH_RefusesEURUnit(t *testing.T) {
	deps := sshDepsForUnit(t, "eur", 2)
	dec := processSSHAuth(deps, testtoken.V4Token(2), testRemoteAddr)
	if dec.Accept {
		t.Fatalf("an EUR token must not be granted SSH time priced as sats; got Seconds=%d", dec.Seconds)
	}
	if !strings.Contains(strings.ToLower(dec.Error), "unit") {
		t.Fatalf("rejection should name the unit problem, got %q", dec.Error)
	}
}

func TestProcessSSH_RefusesEmptyUnit(t *testing.T) {
	deps := sshDepsForUnit(t, "", 8)
	dec := processSSHAuth(deps, testtoken.V4Token(8), testRemoteAddr)
	if dec.Accept {
		t.Fatal("empty unit must be refused, not priced as sats")
	}
}

func TestProcessSSH_AcceptsSat(t *testing.T) {
	deps := sshDepsForUnit(t, "sat", 8)
	dec := processSSHAuth(deps, testtoken.V4Token(8), testRemoteAddr)
	if !dec.Accept {
		t.Fatalf("sat token must be accepted, got %q", dec.Error)
	}
	if dec.Seconds != 8*RateSecPerSat {
		t.Fatalf("Seconds = %d, want %d", dec.Seconds, 8*RateSecPerSat)
	}
}
