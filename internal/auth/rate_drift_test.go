package auth

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The seconds-per-sat rate is declared as an independent constant in each
// binary. Commit 8bc0410 moved it from 60 to 10 and updated three of the four
// sites, leaving cmd/tollgate-fcd behind — so the faucet daemon priced access at
// 6x the rate every other component used, silently.
//
// This test makes that class of drift impossible to reintroduce: every
// declaration in the tree must agree.

var rateDeclRe = regexp.MustCompile(`(?m)^\s*(?:RateSecPerSat|rateSecPerSat)\s*=\s*(\d+)`)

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

// TestRateSecPerSat_AllDeclarationsAgree is the drift guard.
func TestRateSecPerSat_AllDeclarationsAgree(t *testing.T) {
	root := repoRoot(t)

	type decl struct {
		file string
		val  int
	}
	var found []decl

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "vendor" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, m := range rateDeclRe.FindAllSubmatch(body, -1) {
			n, convErr := strconv.Atoi(string(m[1]))
			if convErr != nil {
				continue
			}
			rel, _ := filepath.Rel(root, path)
			found = append(found, decl{file: rel, val: n})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking repo: %v", err)
	}

	if len(found) < 3 {
		t.Fatalf("only found %d RateSecPerSat declarations; expected at least 3 (auth, radius, ssh, fcd) — the regex may be stale", len(found))
	}

	want := found[0].val
	for _, d := range found {
		if d.val != want {
			t.Errorf("rate drift: %s declares %d s/sat but %s declares %d — every component must agree",
				d.file, d.val, found[0].file, want)
		}
	}
}

// The canonical value must be a positive, sane number of seconds. A zero or
// negative rate would grant no access; anything wildly large is almost
// certainly a units mistake.
func TestRateSecPerSat_CanonicalValueSane(t *testing.T) {
	if RateSecPerSat <= 0 {
		t.Fatalf("RateSecPerSat = %d, must be positive", RateSecPerSat)
	}
	if RateSecPerSat > 3600 {
		t.Fatalf("RateSecPerSat = %d s/sat (>1 hour per sat) looks like a units mistake", RateSecPerSat)
	}
}
