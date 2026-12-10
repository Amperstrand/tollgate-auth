package cashu

// Single-writer guard for the wallet directory.
//
// cdk-cli keeps its own database under the wallet dir. In the compose stack two
// services — tollgate-daemon and tollgate-ocpi — mount the SAME tollgate-wallet
// volume (docker/compose/docker-compose.yml:76 and :115). Two concurrent
// `cdk-cli receive` calls from different processes would have one binary writing
// a database the other is mid-transaction on. That is latent today only because
// OCPI defaults to verify-only; one config change makes it live.
//
// flock(2) on a file inside the wallet dir is the right primitive: the lock
// travels with the volume, both containers contend on the same inode, and the
// kernel releases it when the holding process dies — so a crashed redeemer does
// not wedge every future redemption.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// receiveLockName is the lock file. It lives inside the wallet dir on purpose:
// a lock anywhere else would not be shared by containers that mount only that
// volume.
const receiveLockName = ".receive.lock"

// WalletLock is a held exclusive lock.
type WalletLock struct {
	f    *os.File
	once sync.Once
}

// LockWallet takes the wallet's exclusive receive lock, blocking for up to
// defaultLockTimeout. Returns a release function that is safe to call twice.
func LockWallet(walletDir string) (func(), error) {
	return lockWalletTimeout(walletDir, defaultLockTimeout)
}

const defaultLockTimeout = 30 * time.Second

// lockWalletTimeout is the testable core.
func lockWalletTimeout(walletDir string, timeout time.Duration) (func(), error) {
	if walletDir == "" {
		return nil, fmt.Errorf("wallet dir is required")
	}
	if err := os.MkdirAll(walletDir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(walletDir, receiveLockName)

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("opening wallet lock %s: %w", path, err)
	}

	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			lock := &WalletLock{f: f}
			return lock.release, nil
		}
		if err != syscall.EWOULDBLOCK {
			f.Close()
			return nil, fmt.Errorf("flock %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("wallet is busy: another process holds %s (another service sharing this wallet volume is receiving)", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// release drops the lock and closes the file. Idempotent: a double release must
// not close an already-closed fd or unlock a lock someone else now holds.
func (l *WalletLock) release() {
	l.once.Do(func() {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		_ = l.f.Close()
	})
}

// RedeemLocked runs fn while holding the wallet's exclusive receive lock, so a
// redemption from one service cannot interleave with one from another process
// sharing the same wallet volume.
func RedeemLocked(walletDir string, fn func() error) error {
	unlock, err := LockWallet(walletDir)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}
