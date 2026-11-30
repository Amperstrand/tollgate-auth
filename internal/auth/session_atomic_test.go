package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Atomic-replace semantics matter for a paid session: if the process dies
// mid-write, the customer must still find their previously-valid record on
// disk, not a half-written JSON blob they cannot recover from.

func rec(mac string) *SessionRecord {
	return &SessionRecord{
		MAC:      mac,
		Token:    "deadbeef",
		Guest:    "guest-1",
		Mint:     "https://mint.example",
		Amount:   8,
		Unit:     "sat",
		Started:  time.Unix(1700000000, 0).UTC(),
		Duration: 480,
		Source:   "password",
		Class:    "guest",
	}
}

func TestSave_ReplacesViaRenameNotTruncate(t *testing.T) {
	dir := t.TempDir()
	store := &SessionStore{Dir: dir}

	if err := store.Save(rec("AA:BB:CC:DD:EE:FF")); err != nil {
		t.Fatalf("first save: %v", err)
	}
	path := store.Path("AA:BB:CC:DD:EE:FF")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after first save: %v", err)
	}

	// Overwrite with a larger record so a truncate-in-place write changes the inode.
	big := rec("AA:BB:CC:DD:EE:FF")
	big.Guest = "guest-with-a-much-longer-name-to-grow-the-file"
	big.Class = "a" + "very-long-class-name-for-growth"
	if err := store.Save(big); err != nil {
		t.Fatalf("second save: %v", err)
	}

	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after second save: %v", err)
	}
	if os.SameFile(before, after) {
		t.Fatal("Save wrote in place (same inode) — a crash mid-write would leave corrupt JSON; want tmp+rename")
	}

	// And the content must be the new record.
	got, ok := store.Get("AA:BB:CC:DD:EE:FF")
	if !ok {
		t.Fatal("record not loadable after atomic replace")
	}
	if got.Guest != big.Guest {
		t.Fatalf("guest = %q, want %q", got.Guest, big.Guest)
	}
}

// A crash during the write must not destroy the previous good record. We model
// this by making the temp file impossible to write (read-only directory) and
// asserting the original record survives intact.
func TestSave_UnwritableDirLeavesPriorRecordIntact(t *testing.T) {
	dir := t.TempDir()
	store := &SessionStore{Dir: dir}
	mac := "11:22:33:44:55:66"
	if err := store.Save(rec(mac)); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	good, _ := os.ReadFile(store.Path(mac))

	// Make the directory read-only so any new write/rename fails.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Skipf("cannot chmod dir: %v", err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	changed := rec(mac)
	changed.Guest = "should-never-land"
	if err := store.Save(changed); err == nil {
		t.Fatal("Save into a read-only directory reported success")
	}

	still, err := os.ReadFile(store.Path(mac))
	if err != nil {
		t.Fatalf("prior record vanished after failed save: %v", err)
	}
	if string(still) != string(good) {
		t.Fatal("prior record was modified by a failed save — a crash would lose the paid session")
	}
}

// The temp file must not be left behind as garbage that later reads pick up.
func TestSave_NoTempFileLeftBehind(t *testing.T) {
	dir := t.TempDir()
	store := &SessionStore{Dir: dir}
	if err := store.Save(rec("22:33:44:55:66:77")); err != nil {
		t.Fatalf("save: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("leftover temp file %q after successful save", e.Name())
		}
	}
}
