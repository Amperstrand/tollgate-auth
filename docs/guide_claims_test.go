package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Guards for the operator guide's deployment instructions.
//
// Two instructions in this guide were actively wrong, and both were the kind of
// wrong that a reviewer would not catch by reading -- they look plausible, they
// are copy-pasteable, and they fail later in a way that points at the wrong
// component:
//
//  1. The cdk-cli download URL was `releases/latest/download/cdk-cli-$(uname -m)`.
//     That asset does not exist. `curl -sL` writes the 9-byte error page,
//     `chmod +x` succeeds, and the failure surfaces much later as "payment
//     processing failed" -- which reads like a wallet bug, not a download bug.
//
//  2. radtest was the documented way to verify a token. RFC 2865 caps User-Name
//     at 253 octets and a real Cashu token is ~378 characters, so the value is
//     truncated and the server answers "Rejected: invalid Cashu token format".
//     The protocol makes the documented check impossible.
//
// These tests fail if either instruction comes back.
func readGuide(t *testing.T) string {
	t.Helper()
	// Tests run in the package dir, or repo root depending on tooling; try both.
	candidates := []string{
		"operator-guide.md",      // when go test runs inside docs/
		"docs/operator-guide.md", // when run from the repo root
		"../../docs/operator-guide.md",
	}
	for _, c := range candidates {
		if b, err := os.ReadFile(filepath.Clean(c)); err == nil {
			return string(b)
		}
	}
	t.Fatal("docs/operator-guide.md not found from the test's working directory")
	return ""
}

// A cdk-cli download URL must name a version. `cdk-cli-$(uname -m)` and
// `cdk-cli-<arch>` without a version are the broken forms.
func TestGuideDoesNotShipUnversionedCdkCliURL(t *testing.T) {
	guide := readGuide(t)

	// Only INSTRUCTIONS matter, not warnings about them. The guide deliberately
	// quotes the broken form inside a "do not do this" note, so matching the raw
	// string would forbid explaining the trap. Strip blockquote lines first.
	var instructions strings.Builder
	for _, line := range strings.Split(guide, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue
		}
		instructions.WriteString(line)
		instructions.WriteString("\n")
	}
	body := instructions.String()

	badPatterns := []string{
		`cdk-cli-$(uname -m)`,
		`latest/download/cdk-cli-`,
	}
	for _, bad := range badPatterns {
		if strings.Contains(body, bad) {
			t.Fatalf("operator guide contains the broken cdk-cli download form %q.\n"+
				"That URL is not an asset; it returns a tiny error page that curl "+
				"writes happily, so chmod succeeds and the failure only appears as "+
				"'payment processing failed'. Use cdk-cli-<version>-x86_64.", bad)
		}
	}

	// And it must positively document the working form, or the next rewrite
	// silently drops the fix.
	if !strings.Contains(guide, "cdk-cli-${CDK_VER}") && !regexp.MustCompile(`cdk-cli-\d+\.\d+\.\d+-`).MatchString(guide) {
		t.Fatal("operator guide does not show a versioned cdk-cli asset name; " +
			"operators cannot determine the correct download without one")
	}
}

// The guide must not present radtest as a way to verify a Cashu token. Mentioning
// radtest is fine (it does prove the server is up and the secret is right); using
// it with a token, or describing it as the token check, is not.
func TestGuideDoesNotClaimRadtestVerifiesTokens(t *testing.T) {
	guide := readGuide(t)

	// A radtest line whose argument starts cashuA/cashuB is the broken recipe.
	tokenOnRadtest := regexp.MustCompile(`radtest\s+"?(cashu[AB])`)
	if m := tokenOnRadtest.FindString(guide); m != "" {
		t.Fatalf("operator guide passes a Cashu token to radtest (%q). User-Name is "+
			"capped at 253 octets and a token is ~378, so this always fails with an "+
			"invalid-format error that looks like a decode bug.", m)
	}

	// The guide must carry the explanation, so a future editor who wonders why
	// radtest is not used gets the reason inline.
	if !strings.Contains(guide, "253") {
		t.Fatal("operator guide no longer explains the 253-octet User-Name limit; " +
			"that explanation is the reason radtest is unusable for tokens")
	}
	if !strings.Contains(guide, "eapol_test") {
		t.Fatal("operator guide does not point at eapol_test, which is the only " +
			"end-to-end proof of a token over the wire")
	}
}

// The container path is the supported default, so the guide must reference it.
// Before this rewrite the guide had zero mentions of deploy-containers.sh and
// sent every operator down the manual path.
func TestGuideReferencesContainerPath(t *testing.T) {
	guide := readGuide(t)
	if !strings.Contains(guide, "deploy-containers.sh") {
		t.Fatal("operator guide does not reference docker/deploy-containers.sh; " +
			"the container script calls itself the canonical deploy path")
	}
}

// A placeholder RADIUS secret must not be presented as an acceptable default.
// The shipped clients.conf uses `secret = tollgate`, which is published here.
func TestGuideDoesNotRecommendPlaceholderSecret(t *testing.T) {
	guide := readGuide(t)
	// Allow the warning table to name it; reject an instruction to use it.
	if regexp.MustCompile(`-s tollgate\b`).MatchString(guide) {
		// `-s tollgate` is legitimate in an eapol_test example ONLY if the guide
		// also tells the operator to replace it. Require that nearby text.
		if !strings.Contains(guide, "shared secret") {
			t.Fatal("operator guide shows `-s tollgate` without telling the operator " +
				"that the shipped secret is published and must be replaced")
		}
	}
}
