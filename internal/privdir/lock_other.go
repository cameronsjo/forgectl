//go:build !unix

package privdir

import (
	"context"
	"io/fs"
	"os"
	"time"
)

// OpenLockAt is unavailable off Unix.
func OpenLockAt(int, string, fs.FileMode) (*os.File, error) { return nil, ErrUnsupported }

// OpenLockPath opens or creates lockPath off Unix without O_NOFOLLOW.
func OpenLockPath(lockPath string, perm fs.FileMode) (*os.File, error) {
	if perm == 0 {
		perm = 0o600
	}
	return os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, perm) //nolint:gosec // G304: lock path selected by caller
}

// TryFlockFile is a documented no-op off Unix.
func TryFlockFile(*os.File, bool) (bool, error) { return true, nil }

// FlockFile is a documented no-op off Unix.
func FlockFile(context.Context, *os.File, bool, time.Duration, time.Duration) error { return nil }

// UnlockFile is a documented no-op off Unix.
func UnlockFile(*os.File) error { return nil }

// LockAt is unavailable off Unix.
func LockAt(context.Context, int, string, bool, time.Duration, time.Duration) (func(), error) {
	return nil, ErrUnsupported
}

// WithFileLock runs fn directly off Unix where flock is unavailable.
func WithFileLock(_ string, fn func() error) error { return fn() }
