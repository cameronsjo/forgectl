//go:build unix

package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// ledgerFileMode is the mode of every file in the ledger directory.
const ledgerFileMode = 0o600

// fileStore keeps one ledger in <state>/forgectl/surface/<key>.json.
//
// The directory is pinned by descriptor (privdir), and every file below it is
// opened with openat and O_NOFOLLOW, then checked for owner, type and link
// count — the same pattern the launch usage store uses. No later step
// rebuilds a path string, so swapping a name for a symlink after the pin
// redirects nothing.
type fileStore struct {
	stateBase string
	key       string
}

func newFileStore(stateBase, key string) store {
	return fileStore{stateBase: stateBase, key: key}
}

func (s fileStore) dataName() string { return s.key + ".json" }
func (s fileStore) lockName() string { return s.key + ".lock" }

func (s fileStore) pin(create bool) (int, error) {
	return privdir.Pin(privdir.Spec{
		Base:         filepath.Join(s.stateBase, "forgectl"),
		Leaf:         "surface",
		Mode:         0o700,
		AncestorMode: 0o755,
		Create:       create,
	})
}

// confineDir returns the directory confineArgs writes to, created private and
// checked as the ledger's is.
func confineDir(stateBase string) (string, error) {
	spec := privdir.Spec{Base: filepath.Join(stateBase, "forgectl"), Leaf: "git-confine", Mode: 0o700, AncestorMode: 0o755, Create: true}
	fd, err := privdir.Pin(spec)
	if err != nil {
		return "", err
	}
	return filepath.Join(spec.Base, spec.Leaf), unix.Close(fd)
}

func (s fileStore) read() ([]byte, error) {
	dir, err := s.pin(false)
	if errors.Is(err, privdir.ErrAbsent) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // read-only descriptor
	return readAt(dir, s.dataName())
}

func (s fileStore) update(fn func([]byte) ([]byte, error)) error {
	dir, err := s.pin(true)
	if err != nil {
		return fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // nothing to flush on a directory fd

	lock, err := openLockFile(dir, s.lockName())
	if err != nil {
		return err
	}
	defer lock.Close() //nolint:errcheck // closing releases the flock
	if err := privdir.FlockFile(context.Background(), lock, true, 0, 0); err != nil {
		return fmt.Errorf("worker: lock ledger: %w", err)
	}

	current, err := readAt(dir, s.dataName())
	if err != nil {
		return err
	}
	next, err := fn(current)
	if err != nil {
		return err
	}
	return writeAt(dir, s.dataName(), next)
}

// lockPoll is how often lockNamed retries a lock another process holds.
const lockPoll = 50 * time.Millisecond

func (s fileStore) lockNamed(ctx context.Context, suffix string) (func(), error) {
	lock, err := s.openLock(suffix)
	if err != nil {
		return nil, err
	}
	if err := privdir.FlockFile(ctx, lock, true, 0, lockPoll); err != nil {
		_ = lock.Close()
		if errors.Is(err, ctx.Err()) && ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrBriefBusy, ctx.Err())
		}
		return nil, fmt.Errorf("worker: lock %s: %w", suffix, err)
	}
	return func() { _ = lock.Close() }, nil // closing releases the flock
}

// openLockFile opens (creating) the lock file name in the pinned directory dir
// through privdir.OpenFile, which retries APFS's concurrent openat(O_CREAT)
// ENOENT race and refuses symlinks, FIFOs, hardlinks, and foreign owners.
func openLockFile(dir int, name string) (*os.File, error) {
	lock, err := openVerified(dir, name, unix.O_RDWR|unix.O_CREAT)
	if err != nil {
		return nil, err
	}
	return lock, nil
}

// openLock pins the ledger directory and opens (creating) the named lock
// file in it.
func (s fileStore) openLock(suffix string) (*os.File, error) {
	dir, err := s.pin(true)
	if err != nil {
		return nil, fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // the lock file keeps its own descriptor
	return openLockFile(dir, s.key+"."+suffix+".lock")
}

// recordMarkerAt creates the empty file name in the pinned surface directory
// under stateBase. One already there is not an error.
func recordMarkerAt(stateBase, name string) error {
	dir, err := fileStore{stateBase: stateBase}.pin(true)
	if err != nil {
		return fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // synced below
	f, err := openVerified(dir, name, unix.O_RDWR|unix.O_CREAT)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("worker: close %s: %w", name, err)
	}
	if err := unix.Fsync(dir); err != nil {
		return fmt.Errorf("worker: sync ledger directory: %w", err)
	}
	return nil
}

// markerExistsAt reports whether the pinned surface directory under stateBase
// holds the file name.
func markerExistsAt(stateBase, name string) (bool, error) {
	dir, err := fileStore{stateBase: stateBase}.pin(false)
	if errors.Is(err, privdir.ErrAbsent) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // read-only descriptor
	f, err := openVerified(dir, name, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = f.Close() // read-only
	return true, nil
}

// listLedgersAt lists the ledger files in the pinned surface directory under
// stateBase. A directory that does not exist yet holds none.
func listLedgersAt(stateBase string) ([]LedgerID, []string, error) {
	dir, err := fileStore{stateBase: stateBase}.pin(false)
	if errors.Is(err, privdir.ErrAbsent) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("worker: ledger directory: %w", err)
	}
	defer unix.Close(dir) //nolint:errcheck // read-only descriptor
	names, err := listNames(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("worker: list the ledger directory: %w", err)
	}
	var ids []LedgerID
	var bad []string
	for _, name := range names {
		if !isLedgerFileName(name) {
			continue
		}
		data, err := readAt(dir, name)
		if err != nil || data == nil {
			bad = append(bad, name)
			continue
		}
		id, err := ledgerIDOf(name, data)
		if err != nil {
			bad = append(bad, name)
			continue
		}
		ids = append(ids, id)
	}
	return ids, bad, nil
}

// listNames lists the entries of the pinned directory dir through a
// duplicate of its descriptor, so no path is resolved again and dir stays
// open for the caller.
func listNames(dir int) ([]string, error) {
	dup, err := unix.Dup(dir)
	if err != nil {
		return nil, err
	}
	d := os.NewFile(uintptr(dup), "surface")
	names, err := d.Readdirnames(-1)
	d.Close() //nolint:errcheck,gosec // read-only directory descriptor
	return names, err
}

// readAt returns the file's contents, or nil when it does not exist. A file
// larger than maxLedgerBytes is ErrLedgerUnreadable, never read in part.
func readAt(dir int, name string) ([]byte, error) {
	f, err := openVerified(dir, name, unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(f, maxLedgerBytes+1))
	if err != nil {
		// The reason alone, so the text reads as it did before the check
		// moved to privdir: "<sentinel>: <name> is a symlink".
		return nil, fmt.Errorf("%w: %s", ErrLedgerUnreadable, privdir.Reason(err))
	}
	if len(data) > maxLedgerBytes {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrLedgerUnreadable, name, maxLedgerBytes)
	}
	return data, nil
}

// writeAt replaces name atomically via privdir.WriteAtomicAt.
func writeAt(dir int, name string, data []byte) error {
	if err := privdir.WriteAtomicAt(dir, name, data, privdir.AtomicOpts{Perm: ledgerFileMode}); err != nil {
		if errors.Is(err, privdir.ErrUnsafeFile) {
			return fmt.Errorf("%w: %s", ErrLedgerUnreadable, privdir.Reason(err))
		}
		return fmt.Errorf("worker: write ledger: %w", err)
	}
	return nil
}

// openVerified opens name under dir through privdir.OpenFile, which refuses
// anything but a regular, single-link file this user owns that is the object
// the name resolves to, and narrows its mode to ledgerFileMode. An absent
// name is os.ErrNotExist; every refusal is ErrLedgerUnreadable.
func openVerified(dir int, name string, flags int) (*os.File, error) {
	f, err := privdir.OpenFile(dir, name, flags, ledgerFileMode)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, os.ErrNotExist
	case err != nil:
		// The reason alone, so the text reads as it did before the check
		// moved to privdir: "<sentinel>: <name> is a symlink".
		return nil, fmt.Errorf("%w: %s", ErrLedgerUnreadable, privdir.Reason(err))
	}
	return f, nil
}
