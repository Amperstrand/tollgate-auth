package cashu

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Two containers (tollgate-daemon and tollgate-ocpi) mount the same
// tollgate-wallet volume. cdk-cli keeps its own database there, so two
// concurrent `receive` calls from different processes is a corruption hazard —
// latent today only because OCPI defaults to verify-only, and one config change
// away from being real.
//
// A lock file inside the wallet dir is the enforceable guard. These tests pin
// its behaviour without needing two real processes.
func TestWalletLock_ExcludesSecondHolder(t *testing.T) {
	dir := t.TempDir()

	unlock, err := LockWallet(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if unlock == nil {
		t.Fatal("LockWallet returned a nil unlock for a successful lock")
	}

	// A second attempt must not succeed while the first is held. In-process it
	// blocks up to the timeout; with a short timeout it must report busy rather
	// than silently proceeding.
	if _, err := lockWalletTimeout(dir, 100*time.Millisecond); err == nil {
		t.Fatal("a second concurrent holder was allowed; two cdk-cli receives would corrupt the wallet DB")
	}

	unlock()

	// Once released, the lock is re-acquirable.
	unlock2, err := lockWalletTimeout(dir, time.Second)
	if err != nil {
		t.Fatalf("lock not re-acquirable after release: %v", err)
	}
	unlock2()
}

// The lock must be released even when the caller panics in between, or a single
// crash wedges every future redemption.
func TestWalletLock_ReleaseIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	unlock, err := LockWallet(dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	unlock() // must not panic or double-unlock a closed fd

	u, err := lockWalletTimeout(dir, time.Second)
	if err != nil {
		t.Fatalf("lock unavailable after double release: %v", err)
	}
	u()
}

// The lock file lives in the wallet dir, so it travels with the volume and both
// containers contend on the same inode.
func TestWalletLock_FileLivesInWalletDir(t *testing.T) {
	dir := t.TempDir()
	unlock, err := LockWallet(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	if _, err := os.Stat(filepath.Join(dir, ".receive.lock")); err != nil {
		t.Fatalf("lock file not in the wallet dir (%v); a lock elsewhere would not be shared across containers", err)
	}
}

// Concurrent goroutines must serialise rather than all enter at once.
func TestWalletLock_SerialisesConcurrentCallers(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	inside := 0
	maxInside := 0
	var wg sync.WaitGroup

	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, err := lockWalletTimeout(dir, 5*time.Second)
			if err != nil {
				t.Errorf("lock: %v", err)
				return
			}
			defer u()
			mu.Lock()
			inside++
			if inside > maxInside {
				maxInside = inside
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
		}()
	}
	wg.Wait()

	if maxInside > 1 {
		t.Fatalf("%d holders inside the lock at once; the wallet lock does not exclude", maxInside)
	}
}
