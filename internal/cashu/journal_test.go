package cashu

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The receive journal is the durable record of a money-moving receive attempt,
// written BEFORE the cdk-cli call. Its job is to make this sequence recoverable:
//
//	begin  → money may move → the process dies
//
// Without it, a crash between the mint call and the reply is indistinguishable
// from a token that was never presented, and the operator has nothing to
// reconcile against. With it, the attempt is on disk as `pending` and can be
// resolved once its mint can be asked.
//
// These tests pin the lifecycle and the durability properties, not the storage
// format.

func TestJournal_BeginPersistsBeforeEffect(t *testing.T) {
	dir := t.TempDir()
	j, err := OpenJournal(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	rec, err := j.Begin(BeginIntent{
		Reference:  "ref-001",
		MAC:        "aa:bb:cc:dd:ee:ff",
		MintURL:    "https://testnut.cashu.space",
		AmountSats: 8,
		Token:      "cashuBexample",
	})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if rec.State != IntentPending {
		t.Fatalf("state = %q, want pending", rec.State)
	}

	// The record must be on disk already, not buffered in memory: the whole
	// point is that it survives the process dying on the next line.
	raw, err := os.ReadFile(filepath.Join(dir, "ref-001.json"))
	if err != nil {
		t.Fatalf("intent not persisted before the effect: %v", err)
	}
	if !strings.Contains(string(raw), "ref-001") {
		t.Fatalf("persisted record does not contain the reference: %s", raw)
	}
}

// A fresh journal over the same directory must see the pending intent: that is
// what a restarted process does.
func TestJournal_PendingSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	if _, err := j.Begin(BeginIntent{Reference: "ref-002", MintURL: "https://testnut.cashu.space", AmountSats: 8}); err != nil {
		t.Fatal(err)
	}

	j2, err := OpenJournal(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	pending, err := j2.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Reference != "ref-002" {
		t.Fatalf("restart must see the pending intent, got %+v", pending)
	}
}

// pending → granted, and the resolved intent is no longer pending.
func TestJournal_ResolveGranted(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	if _, err := j.Begin(BeginIntent{Reference: "ref-003", AmountSats: 8}); err != nil {
		t.Fatal(err)
	}
	if err := j.Resolve("ref-003", IntentGranted, "session granted"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if p, _ := j.Pending(); len(p) != 0 {
		t.Fatalf("granted intent must not remain pending: %+v", p)
	}
	rec, err := j.Get("ref-003")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != IntentGranted {
		t.Fatalf("state = %q, want granted", rec.State)
	}
	if rec.ResolvedAt.IsZero() {
		t.Fatal("resolved intent must record when it was resolved")
	}
}

// abandoned means stable evidence the mint never took the note: the customer
// keeps their token and may retry with it.
func TestJournal_ResolveAbandoned(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	if _, err := j.Begin(BeginIntent{Reference: "ref-004", AmountSats: 8}); err != nil {
		t.Fatal(err)
	}
	if err := j.Resolve("ref-004", IntentAbandoned, "mint refused: unspent"); err != nil {
		t.Fatal(err)
	}
	rec, _ := j.Get("ref-004")
	if rec.State != IntentAbandoned {
		t.Fatalf("state = %q, want abandoned", rec.State)
	}
}

// Anonymous begin (no reference) still gets a durable, unique identity so two
// concurrent attempts cannot collide on one journal file.
func TestJournal_BeginAssignsReferenceWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		rec, err := j.Begin(BeginIntent{AmountSats: 8})
		if err != nil {
			t.Fatal(err)
		}
		if rec.Reference == "" {
			t.Fatal("begin must assign a reference when the caller does not supply one")
		}
		if seen[rec.Reference] {
			t.Fatalf("duplicate reference %q", rec.Reference)
		}
		seen[rec.Reference] = true
	}
}

// Two attempts must not share a journal file even under concurrency.
func TestJournal_ConcurrentBeginIsSafe(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	var wg sync.WaitGroup
	refs := make([]string, 16)
	for i := range refs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec, err := j.Begin(BeginIntent{AmountSats: 1})
			if err != nil {
				t.Errorf("begin: %v", err)
				return
			}
			refs[i] = rec.Reference
		}(i)
	}
	wg.Wait()

	seen := map[string]bool{}
	for _, r := range refs {
		if seen[r] {
			t.Fatalf("duplicate reference %q under concurrency", r)
		}
		seen[r] = true
	}
	pending, _ := j.Pending()
	if len(pending) != 16 {
		t.Fatalf("pending = %d, want 16", len(pending))
	}
}

// The journal holds bearer material (the token), so the files must not be
// world-readable.
func TestJournal_FilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	if _, err := j.Begin(BeginIntent{Reference: "ref-006", Token: "cashuBsecret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "ref-006.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("journal file mode %o is group/world accessible; tokens are bearer instruments", perm)
	}
}

// Resolving an unknown reference must fail loudly rather than silently creating
// a record — a typo must not look like a successful reconciliation.
func TestJournal_ResolveUnknownFails(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	if err := j.Resolve("nope", IntentGranted, ""); err == nil {
		t.Fatal("resolving an unknown reference must fail")
	}
}

// A reference must not escape the journal directory. References are derived from
// caller-influenced data in some paths, so this is a path-traversal guard.
func TestJournal_RejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	j, _ := OpenJournal(dir)
	for _, bad := range []string{"../escape", "a/b", "/etc/passwd", ".."} {
		if _, err := j.Begin(BeginIntent{Reference: bad, AmountSats: 1}); err == nil {
			t.Fatalf("reference %q must be rejected", bad)
		}
	}
}
