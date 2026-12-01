package auth

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docker-compose mounts the tollgate-wallet volume read-write into TWO services:
// tollgate-daemon and tollgate-auth-ocpi. Only one cdk-cli process may own a
// wallet database at a time — concurrent receive against the same wallet dir is a
// lock/race hazard, and the failure mode is fund loss, not a clean error.
//
// The hazard is latent today only because OCPI defaults to verify-only
// (TOLLGATE_OCPI_REDEEM != true) and therefore never calls cdk-cli. Flipping
// that one env var would silently enable two concurrent writers, and nothing in
// the compose file or the docs says so.
//
// These tests read the compose file as data and enforce two invariants:
//  1. the shared-wallet arrangement must be explicitly commented, and
//  2. the OCPI service must default to verify-only, so the single-writer
//     assumption holds unless an operator deliberately opts out.
//
// This is deliberately a static check. A runtime test would need two real
// containers and a funded wallet; the invariant we can cheaply guarantee is that
// nobody enables the second writer without the documentation travelling with it.

// Go test binaries run with the package directory as their working directory,
// so repo paths are reached relatively. This deliberately avoids a shared
// repoRoot() helper: a helper would have to be introduced by every PR that needs
// it, and duplicating it across parallel branches causes collisions.
func repoRelative(parts ...string) string {
	return filepath.Join(append([]string{"..", ".."}, parts...)...)
}

func composePath(t *testing.T) string {
	t.Helper()
	p := repoRelative("docker", "compose", "docker-compose.yml")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("compose file not present on this branch: %v", err)
	}
	return p
}

func readCompose(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(composePath(t))
	if err != nil {
		t.Fatalf("reading compose file: %v", err)
	}
	return string(body)
}

var walletMountRe = regexp.MustCompile(`(?m)^\s*-\s*tollgate-wallet:/var/lib/cashu-wallet\s*$`)

// TestCompose_WalletMountsAreDocumented fails if more than one service mounts the
// wallet read-write without a single-writer warning present in the file.
func TestCompose_WalletMountsAreDocumented(t *testing.T) {
	text := readCompose(t)
	mounts := walletMountRe.FindAllString(text, -1)

	if len(mounts) < 2 {
		// If only one service mounts it, the hazard does not exist — that is a
		// legitimate future state, so do not fail.
		t.Logf("only %d wallet mount(s); single-writer hazard not present", len(mounts))
		return
	}

	lower := strings.ToLower(text)
	hasWarning := strings.Contains(lower, "single writer") ||
		strings.Contains(lower, "single-writer") ||
		strings.Contains(lower, "one writer") ||
		strings.Contains(lower, "concurrent") && strings.Contains(lower, "wallet")

	if !hasWarning {
		t.Errorf("%d services mount tollgate-wallet read-write but the compose file never warns that only ONE process may own a cdk-cli wallet at a time — concurrent receive risks fund loss", len(mounts))
	}
}

// TestCompose_OCPIDefaultsToVerifyOnly asserts the second writer stays inert by
// default. TOLLGATE_OCPI_REDEEM must not be hardcoded to "true" anywhere in the
// file, because that would enable a real cdk-cli redemption path in the OCPI
// container while the daemon is also running.
func TestCompose_OCPIDefaultsToVerifyOnly(t *testing.T) {
	text := readCompose(t)

	// Strip comments first: the file legitimately MENTIONS TOLLGATE_OCPI_REDEEM=true
	// in the warning that explains why not to set it. Only live YAML counts.
	var live []string
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "#") {
			continue
		}
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		live = append(live, line)
	}
	liveText := strings.Join(live, "\n")

	redeemTrueRe := regexp.MustCompile(`(?i)TOLLGATE_OCPI_REDEEM\s*[:=]\s*"?true"?`)
	if m := redeemTrueRe.FindString(liveText); m != "" {
		t.Fatalf("compose sets %q — that enables a second concurrent cdk-cli writer against the shared wallet. Either give OCPI its own wallet volume or document the single-writer lock.", m)
	}
}

// The single-writer rule must be stated somewhere an operator will actually read,
// not only inside the compose comments.
func TestDocs_StateSingleWriterWalletRule(t *testing.T) {
	candidates := []string{
		repoRelative("docker", "README.md"),
		repoRelative("docs", "operator-guide.md"),
	}
	found := false
	for _, rel := range candidates {
		body, err := os.ReadFile(rel)
		if err != nil {
			continue
		}
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "single writer") || strings.Contains(lower, "single-writer") {
			found = true
			break
		}
	}
	if !found {
		t.Error("no operator-facing doc states the single-writer wallet rule; the compose comment alone is too easy to miss")
	}
}
