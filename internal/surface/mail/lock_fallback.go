//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly)

package mail

import (
	"sync"
	"time"
)

// lockWait is unused here: a mutex has no timed wait.
const lockWait = 30 * time.Second

// Cross-session messaging runs on macOS and Linux. Where flock is unavailable the
// package still builds, and locking falls back to one process-wide mutex.
var fallbackMu sync.Mutex

func lockFile(path string, wait time.Duration) (func(), error) {
	_, _ = path, wait
	fallbackMu.Lock()
	return fallbackMu.Unlock, nil
}
