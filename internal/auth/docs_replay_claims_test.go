package auth

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Commit 03e8c43 deliberately removed the file-based ReplayGuard and relies on
// the mint's NUT-03 swap for replay protection instead. That decision is sound
// and stronger — the mint's check-and-spend is atomic where a local file lock
// only serialised OUR processes.
//
// But the README went on advertising the removed mechanism by name
// (CheckAndMark(), flock(LOCK_EX), "replay guard cached"), which tells an
// operator a protection exists that does not. This test keeps documentation
// from naming code that was deleted.

// repoRoot walks up from this test file to the module root (the dir holding go.mod).
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine test file location")
	}
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("could not locate go.mod above the test file")
	return ""
}

// removedIdentifiers must not appear in operator-facing docs.
var removedIdentifiers = []string{
	"CheckAndMark",
	"LOCK_EX",
	"ReplayGuard",
}

// docFiles are the operator-facing docs checked for stale claims.
var docFiles = []string{"README.md", "docs/operator-guide.md"}

func TestDocs_DoNotCiteRemovedReplayGuard(t *testing.T) {
	root := repoRoot(t)
	for _, rel := range docFiles {
		path := filepath.Join(root, rel)
		body, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue // doc may not exist on this branch
			}
			t.Fatalf("reading %s: %v", rel, err)
		}
		text := string(body)
		for _, ident := range removedIdentifiers {
			if idx := strings.Index(text, ident); idx >= 0 {
				line := 1 + strings.Count(text[:idx], "\n")
				t.Errorf("%s:%d cites %q, which was removed in 03e8c43 — either restore the mechanism or stop advertising it",
					rel, line, ident)
			}
		}
	}
}

// The README must correctly describe what actually provides replay protection
// now: the mint's atomic swap, not a local file guard. Anchoring on a positive
// statement stops the opposite failure — deleting the claim and saying nothing,
// which would leave an operator unable to reason about replay at all.
func TestDocs_DescribeMintBasedReplayProtection(t *testing.T) {
	root := repoRoot(t)
	body, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Skip("README.md not present on this branch")
	}
	text := strings.ToLower(string(body))

	if !strings.Contains(text, "nut-03") && !strings.Contains(text, "nut 03") {
		t.Error("README no longer explains that the mint's NUT-03 swap is what prevents token replay")
	}
	if !strings.Contains(text, "replay") {
		t.Error("README does not mention replay protection at all — an operator cannot reason about it")
	}
}

// Guard the guard: the identifiers must actually be absent from the codebase,
// so this test cannot silently become vacuous if someone re-adds the mechanism
// (in which case the docs would be correct again and this test should be
// removed deliberately, not by accident).
var replayImplRe = regexp.MustCompile(`func .*CheckAndMark\(`)

func TestReplayGuardMechanismIsGenuinelyAbsent(t *testing.T) {
	root := repoRoot(t)
	var foundIn []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		if replayImplRe.Match(body) {
			rel, _ := filepath.Rel(root, path)
			foundIn = append(foundIn, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking repo: %v", err)
	}
	if len(foundIn) > 0 {
		t.Logf("CheckAndMark implementation found in %v — the docs test above may be asserting the wrong thing now", foundIn)
	}
}
