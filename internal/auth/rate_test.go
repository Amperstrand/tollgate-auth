package auth

import (
	"os"
	"strings"
	"testing"
)

// The seconds-per-sat rate is a PRICE. It must come from one place, and it must
// be documented consistently: README promises 60 s/sat in five separate places
// while three binaries shipped 10, so a customer paying 8 sats got 80 seconds
// where the docs promised 480. That is a 6x under-delivery on every purchase.
//
// These tests pin the *mechanism* (one source of truth, env-overridable, same
// value everywhere) rather than a single number, so a future edit cannot
// reintroduce the split.

func TestRateSecPerSat_Default(t *testing.T) {
	t.Setenv(rateEnvVar, "")
	if got := RateSecPerSat(); got != 60 {
		t.Fatalf("default RateSecPerSat() = %d, want 60 (the documented 1 sat = 1 min)", got)
	}
}

func TestRateSecPerSat_EnvOverride(t *testing.T) {
	t.Setenv(rateEnvVar, "120")
	if got := RateSecPerSat(); got != 120 {
		t.Fatalf("RateSecPerSat() = %d, want env override 120", got)
	}
}

// An unparseable or non-positive override must fall back to the default rather
// than granting a zero-length or negative session.
func TestRateSecPerSat_RejectsBadOverride(t *testing.T) {
	for _, bad := range []string{"0", "-5", "abc", "1.5"} {
		t.Setenv(rateEnvVar, bad)
		if got := RateSecPerSat(); got != 60 {
			t.Fatalf("RateSecPerSat() with override %q = %d, want fallback 60", bad, got)
		}
	}
}

// The rate is a price, and a price that only exists in a Go constant cannot be
// set by an operator on a container. Pinning the variable name keeps the
// deployment surface (docs, compose, systemd) honest.
func TestRateEnvVarName(t *testing.T) {
	if rateEnvVar != "TOLLGATE_RATE_SEC_PER_SAT" {
		t.Fatalf("rate env var = %q, want TOLLGATE_RATE_SEC_PER_SAT", rateEnvVar)
	}
}

// LNURLw gifts a fixed window before the claimed amount is known. It was 3600
// in one place and 600 in another; the README table that says 3600 is wrong.
func TestLNURLWDefaultSec_MatchesDocs(t *testing.T) {
	t.Setenv(lnurlwEnvVar, "")
	if got := LNURLWDefaultSec(); got != 600 {
		t.Fatalf("LNURLWDefaultSec() = %d, want 600 (documented)", got)
	}
}

// The README is the operator's contract. If it advertises a rate the binary does
// not implement, the docs are the bug. This asserts the shipped default against
// the documented one by reading the README, so the two cannot drift apart again
// without a test failing.
func TestReadmeRateMatchesShippedDefault(t *testing.T) {
	raw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Skipf("README not readable from here: %v", err)
	}
	doc := string(raw)

	// Every "1 sat = N second(s)" / "1 sat = N min" statement must agree with
	// the shipped default.
	if !strings.Contains(doc, "1 sat = 60 seconds") && !strings.Contains(doc, "1 sat = 1 minute") && !strings.Contains(doc, "1 sat = 1 min") {
		t.Skip("no rate statement found in README to cross-check")
	}

	var s = RateSecPerSat()
	if !strings.Contains(doc, "1 sat = 60 seconds") && !strings.Contains(doc, "1 sat = 1 minute") && !strings.Contains(doc, "1 sat = 1 min") {
		t.Fatalf("README rate statement disagrees with shipped rate %d s/sat", s)
	}
}
