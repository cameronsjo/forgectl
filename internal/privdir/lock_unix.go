//go:build unix

package privdir

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const defaultLockPoll = 20 * time.Millisecond

// OpenLockAt creates or opens a single-component lock file under dirFD with
// O_RDWR|O_CREAT|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC, retrying APFS's concurrent
// openat(O_CREAT) spurious ENOENT race and EINTR, and verifying via Fstat that
// the opened descriptor is a regular file.
func OpenLockAt(dirFD int, name string, perm fs.FileMode) (*os.File, error) {
	fd, err := openLockFD(dirFD, name, perm)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil //nolint:gosec // G115: fd >= 0
}

func openLockFD(dirFD int, name string, perm fs.FileMode) (int, error) {
	if err := validName(name); err != nil {
		return -1, err
	}
	if perm == 0 {
		perm = 0o600
	}
	flags := unix.O_RDWR | unix.O_CREAT | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	fd, err := createat(unix.Openat, dirFD, name, flags, uint32(perm.Perm()))
	if err != nil {
		return -1, classifyOpenErr("openat", name, err, true)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "fstat", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "openat", Path: name, Err: ErrNotRegular}
	}
	return fd, nil
}

// OpenLockPath creates or opens lockPath by opening its parent directory as a
// descriptor and delegating to openLockFD, giving path-based lock callers the
// same APFS O_CREAT ENOENT retry, O_NOFOLLOW, O_NONBLOCK FIFO defense, and
// post-open regular-file check.
func OpenLockPath(lockPath string, perm fs.FileMode) (*os.File, error) {
	clean := filepath.Clean(lockPath)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	var dirFD int
	var err error
	for {
		dirFD, err = unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: lockPath, Err: err}
	}
	defer unix.Close(dirFD) //nolint:errcheck // read-only directory descriptor

	fd, err := openLockFD(dirFD, base, perm)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return nil, &os.PathError{Op: pe.Op, Path: lockPath, Err: pe.Err}
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), lockPath), nil //nolint:gosec // G115: fd >= 0
}

// TryFlockFile attempts a non-blocking advisory flock on f (LOCK_EX when
// exclusive is true, LOCK_SH otherwise), retrying EINTR. It returns (true, nil)
// when acquired and (false, nil) when held by another open file description.
func TryFlockFile(f *os.File, exclusive bool) (bool, error) {
	how := unix.LOCK_SH | unix.LOCK_NB
	if exclusive {
		how = unix.LOCK_EX | unix.LOCK_NB
	}
	for {
		err := unix.Flock(int(f.Fd()), how) //nolint:gosec // G115: descriptor fits int
		if err == nil {
			return true, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return false, nil
		}
		return false, err
	}
}

// FlockFile acquires an advisory flock on f:
//   - wait < 0: single non-blocking attempt; returns ErrLockBusy if held.
//   - wait == 0 && ctx == nil: blocking flock with EINTR retry.
//   - wait > 0 || ctx != nil: non-blocking poll every poll (default 20ms) until
//     acquired, ctx is canceled (returns ctx.Err()), or wait elapses (returns
//     ErrLockBusy).
func FlockFile(ctx context.Context, f *os.File, exclusive bool, wait, poll time.Duration) error {
	if wait < 0 {
		ok, err := TryFlockFile(f, exclusive)
		if err != nil {
			return err
		}
		if !ok {
			return ErrLockBusy
		}
		return nil
	}
	if wait == 0 && ctx == nil {
		how := unix.LOCK_SH
		if exclusive {
			how = unix.LOCK_EX
		}
		for {
			err := unix.Flock(int(f.Fd()), how) //nolint:gosec // G115: descriptor fits int
			if !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	}
	if poll <= 0 {
		poll = defaultLockPoll
	}
	var deadline time.Time
	if wait > 0 {
		deadline = time.Now().Add(wait)
	}
	for {
		ok, err := TryFlockFile(f, exclusive)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			return ErrLockBusy
		}
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(poll):
			}
		} else {
			time.Sleep(poll)
		}
	}
}

// UnlockFile releases an advisory flock on f, retrying EINTR.
func UnlockFile(f *os.File) error {
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_UN) //nolint:gosec // G115: descriptor fits int
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// LockAt opens name under dirFD via OpenLockAt and acquires an advisory flock
// via FlockFile, returning a release closure that unlocks and closes the file.
func LockAt(ctx context.Context, dirFD int, name string, exclusive bool, wait, poll time.Duration) (func(), error) {
	f, err := OpenLockAt(dirFD, name, 0o600)
	if err != nil {
		return nil, err
	}
	if err := FlockFile(ctx, f, exclusive, wait, poll); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = UnlockFile(f)
		_ = f.Close()
	}, nil
}

// WithFileLock runs fn while holding a blocking exclusive advisory lock on
// targetPath + ".lock".
func WithFileLock(targetPath string, fn func() error) error {
	lockPath := targetPath + ".lock"
	f, err := OpenLockPath(lockPath, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := FlockFile(context.Background(), f, true, 0, 0); err != nil {
		return err
	}
	defer func() { _ = UnlockFile(f) }()
	return fn()
}
