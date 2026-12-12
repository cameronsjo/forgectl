// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package restore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// ErrLocked reports another restore holding the lock.
var ErrLocked = errors.New("another forgectl resume restore is applying")

// Lock takes an exclusive flock on <dir>/restore.lock without waiting, the
// pattern of resume's hooks lock: a second restore exits at once instead of
// reopening the same sessions. The returned func releases it.
func Lock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	// O_NOFOLLOW: a planted restore.lock symlink is refused rather than followed.
	f, err := os.OpenFile(filepath.Join(dir, "restore.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600) // #nosec G304 -- fixed name under forgectl's own state dir
	if err != nil {
		return nil, fmt.Errorf("open the restore lock: %w", termsafe.Error(err))
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close() // the lock was never taken; the flock error is the one to report
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("take the restore lock: %w", err)
	}
	// Closing the descriptor releases the flock; so does process exit.
	return func() { _ = f.Close() }, nil
}

func openAppendNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600) // #nosec G304 -- fixed name under forgectl's own state dir
}

func openTruncNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600) // #nosec G304 -- name built from a validated kind and UUID
}
