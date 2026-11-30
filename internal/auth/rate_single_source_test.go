package auth

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The original defect was not one wrong number — it was that three binaries each
// carried their own copy, so each one could drift independently and every test
// still passed, because each test only ever compared a binary against itself.
//
// This test greps the tree for a re-declared rate constant. If one is ever added
// back, this fails and names the file, instead of waiting for a 6x price error to
// reach a customer.
func TestNoLocalRateRedeclaration(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("grep", "-rn", "--include=*.go",
		// Production-shaped names only. A deliberately-named test fixture
		// (fixtureRateSecPerSat) is not a competing default and must not be
		// flagged, or the guard cries wolf and gets ignored.
		"-e", `\bRateSecPerSat\s*[:=]\s*[0-9]`,
		"-e", `\brateSecPerSat\s*[:=]\s*[0-9]`,
		root,
	).CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return // no matches: exactly what we want
		}
		t.Fatalf("grep failed: %v (%s)", err, out)
	}

	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		// Allow the single declaration in rate.go and any test fixtures.
		if strings.Contains(line, "internal/auth/rate.go") {
			continue
		}
		if strings.Contains(line, "_test.go") {
			continue
		}
		// A distinct identifier that merely contains the name is a fixture.
		if strings.Contains(line, "fixtureRateSecPerSat") {
			continue
		}
		t.Errorf("rate constant re-declared outside internal/auth/rate.go: %s", line)
	}
}
