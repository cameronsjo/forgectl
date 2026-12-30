//go:build unix

package env

import (
	"context"
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/privdir"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// withFileLock runs fn while holding an exclusive lock on the target's
// name + ".lock" inside the pinned directory — closing the concurrent-set
// window commitSet's writeAtomic leaves open: writeAtomic's tmp+rename
// prevents a TORN read, but not a LOST update, since two concurrent sets both
// parse the same starting Document, each mutate their own key, and whichever
// rename lands second silently discards the first's write. Holding the lock
// across parse→write (see commitSet) forces the second caller's parse to
// observe the first caller's already-written file, so both mutations survive.
//
// The lock file is a sibling, never the target itself — flock locks an open
// file description, not a name, so locking the target directly would still
// race with writeAtomic's rename swapping the directory entry out from under
// it. The kernel releases the flock automatically when the descriptor closes
// (including on process death), so there is no stale-lock file to detect or
// clean up — only the (harmless, non-secret) lock file itself persists.
//
// # Why the lock name gets its own checks
//
// The lock name is derived, not resolved, so it does not inherit the target's.
// It needs them: a repo shipping `.env.lock` as a SYMLINK made `env set`
// create a file wherever it pointed while reporting an ordinary success. Git
// stores a symlink as mode 120000, so a hostile repo delivers that by being
// cloned — no local step required.
//
// Three checks, and which one fires is worth stating precisely because the
// intuitive guess is wrong. The Lstat below refuses a non-regular entry that
// is already there, and gives the operator the actionable message — but it is
// NOT what makes the refusal sound, because its answer is stale the moment it
// returns. O_NOFOLLOW refuses a symlink, including a dangling one, and closes
// the Lstat→open window for a symlink ONLY. A swap to a FIFO inside that same
// window is not a symlink, so nothing above catches it; openLock's own
// post-open check on the descriptor is what does. The reason to refuse a FIFO
// is not that the open would block — an O_RDWR open on one returns immediately
// (measured) — it is that locking and writing through it is meaningless, and
// two writers on two FIFO inodes would both think they held this lock.
//
// Containment needs no separate check here, and the one that used to be here
// was worse than nothing: sandbox.WithinWorkspace falls back to the
// UNRESOLVED path string when EvalSymlinks fails, and a lock file that does
// not exist yet always fails that way — so it returned true for a symlink
// pointing anywhere, while reading like a containment guard. The descriptor is
// the real control: the lock is created relative to a directory already proven
// to be inside the repository, so it cannot land outside one.
func withFileLock(t Target, fn func() error) error {
	lockName := t.base + ".lock"

	if _, regular, exists, err := t.dir.lstat(lockName); err != nil {
		return fmt.Errorf("stat the lock file for %s: %w", termsafe.QuotePath(t.Rel()), termsafe.Error(err))
	} else if exists && !regular {
		// Names neither path: the offending entry is repo-controlled content,
		// and the actionable fact is its role, not its name.
		return errors.New("refusing to lock: the lock file exists and is not a regular file")
	}

	f, err := t.dir.openLock(lockName)
	if err != nil {
		if errors.Is(err, errIsSymlink) {
			return errors.New("refusing to lock: the lock file is a symlink")
		}
		return fmt.Errorf("open the lock file for %s: %w", termsafe.QuotePath(t.Rel()), termsafe.Error(err))
	}
	defer func() { _ = f.Close() }()

	if err := privdir.FlockFile(context.Background(), f, true, 0, 0); err != nil {
		return fmt.Errorf("lock %s: %w", termsafe.QuotePath(t.Rel()), termsafe.Error(err))
	}
	defer func() { _ = privdir.UnlockFile(f) }()

	// Under the lock and before fn creates any scratch of its own: see
	// scanLeftovers for why both orderings matter.
	if err := scanLeftovers(t); err != nil {
		return err
	}
	return fn()
}
