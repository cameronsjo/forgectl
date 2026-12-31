//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package mail

import (
	"context"
	"errors"
	"time"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// lockWait bounds how long a sender or flusher waits for another one. A flush
// can hold the lock across several deliveries, each bounded by its adapter's
// timeout, so this is generous.
const lockWait = 30 * time.Second

// lockFile takes an exclusive advisory lock on path, creating it mode 0600
// with O_NOFOLLOW|O_NONBLOCK, regular-file verification, and APFS O_CREAT
// ENOENT retry. It waits up to wait. The returned func releases it.
func lockFile(path string, wait time.Duration) (func(), error) {
	f, err := privdir.OpenLockPath(path, 0o600)
	if err != nil {
		return nil, err
	}
	if err := privdir.FlockFile(context.Background(), f, true, wait, 25*time.Millisecond); err != nil {
		_ = f.Close()
		if errors.Is(err, privdir.ErrLockBusy) {
			return nil, ErrLockTimeout
		}
		return nil, err
	}
	return func() {
		_ = privdir.UnlockFile(f)
		_ = f.Close()
	}, nil
}
