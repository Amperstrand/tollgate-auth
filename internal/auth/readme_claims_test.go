package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The README is the operator's contract, and it has drifted from the code before
// in a way that mattered: it advertised a SHA256 replay guard (CheckAndMark with
// flock) as "Fixed" long after that code was deleted. An advertised protection
// that does not exist is worse than no claim at all, because it stops anyone
// from checking.
//
// This test keeps the two honest by asserting that any function the README names
// as a live protection actually exists outside test doubles.
func TestReadmeDoesNotAdvertiseDeletedGuards(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	doc := string(readme)

	// Symbols the README must not claim as live protection. Add to this list
	// when a guard is removed rather than leaving the claim behind.
	deleted := []string{"CheckAndMark"}

	for _, sym := range deleted {
		if !strings.Contains(doc, sym) {
			continue
		}
		// The README mentions it. That is only acceptable if it is being
		// described as removed or historical, not as active protection.
		if mentionsAsLiveProtection(doc, sym) {
			t.Errorf("README advertises %q as live protection, but it exists only in test doubles; "+
				"either restore the guard or stop claiming it", sym)
		}
	}
}

// mentionsAsLiveProtection looks for the symbol on a line that does not also mark
// it as removed/historical/legacy.
func mentionsAsLiveProtection(doc, sym string) bool {
	historical := []string{"removed", "deleted", "no longer", "previously", "was replaced", "historical", "legacy", "instead"}
	for _, line := range strings.Split(doc, "\n") {
		if !strings.Contains(line, sym) {
			continue
		}
		lower := strings.ToLower(line)
		isHistorical := false
		for _, h := range historical {
			if strings.Contains(lower, h) {
				isHistorical = true
				break
			}
		}
		if !isHistorical {
			return true
		}
	}
	return false
}
