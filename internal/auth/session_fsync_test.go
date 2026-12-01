package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sampleRec(mac string) *SessionRecord {
	return &SessionRecord{
		MAC:      mac,
		Guest:    "radius-abc123",
		Mint:     "https://testnut.cashu.space",
		Amount:   8,
		Unit:     "sat",
		Started:  time.Now(),
		Duration: 480,
	}
}

// A rename without fsync makes the DIRECTORY entry atomic but says nothing about
// the file's CONTENT reaching disk. After a power loss the path can therefore
// exist with a correct name and zero bytes — a valid-looking session that is not
// there, for a customer whose proofs are already spent.
//
// This cannot be observed by simulating a crash in a unit test, so it is asserted
// structurally instead: the save path must fsync the file before renaming it. A
// test that only checks the file is readable would pass with or without fsync,
// which is why the existing suite did not catch its absence.
func TestSave_FsyncsBeforeRename(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "internal", "auth", "auth.go"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)

	i := strings.Index(body, "func (s *SessionStore) Save(")
	if i < 0 {
		t.Fatal("Save not found")
	}
	end := strings.Index(body[i:], "\n}\n")
	if end < 0 {
		t.Fatal("end of Save not found")
	}
	fn := body[i : i+end]

	syncAt := strings.Index(fn, ".Sync()")
	renameAt := strings.Index(fn, "os.Rename(")
	if syncAt < 0 {
		t.Fatal("Save does not fsync the temp file: a rename alone can leave a zero-length session after a power loss")
	}
	if renameAt < 0 {
		t.Fatal("Save does not rename")
	}
	if syncAt > renameAt {
		t.Fatal("Save fsyncs AFTER renaming; the fsync must happen before the rename to be meaningful")
	}
}

// A first-ever save into a directory that does not exist must work. It previously
// failed outright with ENOENT, because nothing created the directory.
func TestSave_CreatesMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "sessions")
	s := &SessionStore{Dir: dir}
	if err := s.Save(sampleRec("aa:bb:cc:00:11:22")); err != nil {
		t.Fatalf("save into a missing dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "aabbcc001122.json")); err != nil {
		t.Fatalf("expected session file: %v", err)
	}
}

// The committed file must be complete valid JSON, and no temp file may survive.
func TestSave_CompleteJSONNoTempLeft(t *testing.T) {
	dir := t.TempDir()
	s := &SessionStore{Dir: dir}
	mac := "de:ad:be:ef:00:01"

	if err := s.Save(sampleRec(mac)); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(s.Path(mac))
	if err != nil {
		t.Fatal(err)
	}
	var rec SessionRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("saved file is not valid JSON (%v): %q", err, raw)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// A pre-existing record must survive a failed save untouched, and the failure
// must be reported rather than swallowed.
func TestSave_FailureKeepsPriorRecord(t *testing.T) {
	dir := t.TempDir()
	s := &SessionStore{Dir: dir}
	mac := "aa:aa:aa:aa:aa:99"

	if err := s.Save(sampleRec(mac)); err != nil {
		t.Fatalf("first save: %v", err)
	}
	before, err := os.ReadFile(s.Path(mac))
	if err != nil {
		t.Fatal(err)
	}

	// Make the directory read-only so the temp write fails.
	if err := os.Chmod(dir, 0500); err != nil {
		t.Skipf("cannot chmod: %v", err)
	}
	defer os.Chmod(dir, 0700)

	rec := sampleRec(mac)
	rec.Amount = 999
	if err := s.Save(rec); err == nil {
		t.Fatal("a save into a read-only directory must report failure")
	}

	after, err := os.ReadFile(s.Path(mac))
	if err != nil {
		t.Fatalf("prior record unreadable after failed save: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("failed save modified the prior record")
	}
}

// Concurrent saves of different MACs must not share a temp path and race.
func TestSave_ConcurrentDistinctMACs(t *testing.T) {
	dir := t.TempDir()
	s := &SessionStore{Dir: dir}
	macs := []string{"aa:aa:aa:aa:aa:01", "aa:aa:aa:aa:aa:02", "aa:aa:aa:aa:aa:03"}

	var wg sync.WaitGroup
	for _, m := range macs {
		wg.Add(1)
		go func(mac string) {
			defer wg.Done()
			if err := s.Save(sampleRec(mac)); err != nil {
				t.Errorf("save %s: %v", mac, err)
			}
		}(m)
	}
	wg.Wait()

	for _, m := range macs {
		if _, ok := s.Get(m); !ok {
			t.Fatalf("session for %s missing", m)
		}
	}
}
