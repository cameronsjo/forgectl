//go:build unix

package env

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// errIsSymlink is returned when a name that was resolved to a non-symlink is a
// symlink by the time it is opened. It names no path: the caller composes the
// message from the repo-relative form it already holds.
var errIsSymlink = errors.New("path became a symlink after it was resolved")

// errNotRegular is returned for a name that exists but is not a regular file —
// a directory, a socket, or a FIFO swapped in after resolution.
var errNotRegular = errors.New("path is not a regular file")

// dirFlags open a directory for use as an anchor. Each flag is load-bearing:
// O_DIRECTORY refuses a non-directory rather than returning a descriptor that
// fails later, O_NOFOLLOW refuses a symlinked final component, O_CLOEXEC keeps
// the descriptor out of any child process, and O_RDONLY is all an anchor needs
// — the writes happen through *at syscalls relative to it, not through it.
// The same set internal/privdir uses for the same reason.
const dirFlags = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_RDONLY

// dirPin is an open handle on the directory containing a target, held from
// resolution until the last operation on that target completes.
//
// # Why a descriptor rather than a re-check
//
// This is what closes the confirmation-window exploit rather than narrowing
// it. Resolving a path and then operating on it by STRING re-walks every
// component at use time, so anything that changed in between takes effect —
// and for the --any-file confirmation the gap is the operator's think-time at
// a prompt, seconds to minutes. An O_NOFOLLOW on the final component is not
// enough, because swapping an intermediate DIRECTORY redirects the whole
// operation just as well: measured, a prompt reading "sub/config" wrote
// core.fsmonitor into .git/config and exited zero.
//
// A descriptor refers to the inode, not the name. Once this is open, every
// openat/renameat/fstatat relative to it reaches the directory that was
// resolved, whatever the path now spells. There is no window to race because
// there is no second resolution.
//
// # The boundary this does NOT claim
//
// Pinning happens by path, immediately after resolution, so the components of
// the parent path are walked once more at that moment — a window measured in
// microseconds rather than in operator think-time. Eliminating even that would
// need a component-by-component openat walk from the repository root. The
// exploitable window was the prompt; this closes it completely, and what
// remains is the ordinary same-uid local race that predates this code.
type dirPin struct{ fd int }

// pinDir opens path as an anchor directory via privdir.PinDirPath.
func pinDir(path string) (*dirPin, error) {
	fd, err := privdir.PinDirPath(path, false, 0, 0)
	switch {
	case errors.Is(err, privdir.ErrSymlink), errors.Is(err, privdir.ErrNotADirectory):
		return nil, errIsSymlink
	case err != nil:
		return nil, err
	}
	return &dirPin{fd: fd}, nil
}

// close releases the descriptor. The error is dropped deliberately: the only
// failure a close on a read-only descriptor reports is that it was already
// closed, and no caller decision depends on it.
func (d *dirPin) close() {
	if d != nil && d.fd >= 0 {
		_ = unix.Close(d.fd)
		d.fd = -1
	}
}

// openRegular opens name inside the pinned directory for reading, refusing a
// symlink and anything that is not a regular file via privdir.OpenRegularAt.
func (d *dirPin) openRegular(name string) (*os.File, error) {
	f, err := privdir.OpenRegularAt(d.fd, name, privdir.RegularOpts{})
	switch {
	case errors.Is(err, privdir.ErrSymlink):
		return nil, errIsSymlink
	case errors.Is(err, privdir.ErrNotRegular):
		return nil, errNotRegular
	case err != nil:
		return nil, err
	}
	return f, nil
}

// openLock creates or opens name inside the pinned directory as a lock file via
// privdir.OpenLockAt (APFS O_CREAT ENOENT retry, O_NOFOLLOW, O_NONBLOCK, and
// post-open regular-file check).
func (d *dirPin) openLock(name string) (*os.File, error) {
	f, err := privdir.OpenLockAt(d.fd, name, 0o600)
	switch {
	case errors.Is(err, privdir.ErrSymlink):
		return nil, errIsSymlink
	case errors.Is(err, privdir.ErrNotRegular):
		return nil, errNotRegular
	case err != nil:
		return nil, err
	}
	return f, nil
}

// lstat reports name's permission bits and whether it is a regular file,
// without following a symlink, plus whether it exists at all.
//
// Permission bits and the regular-file answer come back separately rather than
// as one os.FileMode because unix.Stat_t.Mode is a raw st_mode, whose type
// bits do not share a layout with os.FileMode's. Converting it wholesale and
// calling IsRegular() on the result compiles, runs, and is always wrong — so
// the type bits are tested here, against unix.S_IFMT, where they mean what
// they say.
func (d *dirPin) lstat(name string) (perm os.FileMode, regular, exists bool, err error) {
	var st unix.Stat_t
	if serr := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); serr != nil {
		if errors.Is(serr, unix.ENOENT) {
			return 0, false, false, nil
		}
		return 0, false, false, serr
	}
	return os.FileMode(st.Mode).Perm(), st.Mode&unix.S_IFMT == unix.S_IFREG, true, nil
}

// sameFile reports whether names a and b in the pinned directory are one
// file, compared by device and inode without following a symlink. On a
// case-insensitive volume `.ENV` and `.env` are the same file under two
// spellings, which is what the leftover scan's case-twin note must not
// mistake for two targets.
func (d *dirPin) sameFile(a, b string) (bool, error) {
	var sa, sb unix.Stat_t
	if err := unix.Fstatat(d.fd, a, &sa, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false, err
	}
	if err := unix.Fstatat(d.fd, b, &sb, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false, err
	}
	return sa.Dev == sb.Dev && sa.Ino == sb.Ino, nil
}

// tempNameBytes is the random component of a temp file name. Ten bytes of
// base32 is plenty to make a collision a non-event while keeping the name
// short enough to stay readable if one is ever left behind.
const tempNameBytes = 10

// createTemp creates a uniquely-named 0600 file inside the pinned directory
// and returns it with its name.
//
// os.CreateTemp cannot be used: it takes a directory PATH, which is the
// re-resolution this type exists to avoid. So the unique name is generated
// here and created with O_EXCL relative to the descriptor, which is also a
// stronger uniqueness guarantee than a probe-then-create.
func (d *dirPin) createTemp(prefix string) (*os.File, string, error) {
	return privdir.CreateTempAt(d.fd, prefix+"*.tmp", 0o600, nil)
}

// names lists the pinned directory's entries.
//
// It opens "." relative to the descriptor rather than reading the descriptor
// itself. Reading a directory advances its offset, and the pin outlives this
// call, so the listing gets a descriptor of its own on the same inode. It is
// the same directory, whatever the path now spells.
func (d *dirPin) names() ([]string, error) {
	fd, err := unix.Openat(d.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), ".")
	defer func() { _ = f.Close() }()
	return f.Readdirnames(-1)
}

// remove unlinks name inside the pinned directory.
func (d *dirPin) remove(name string) error {
	return unix.Unlinkat(d.fd, name, 0)
}

// mkScratchDir creates a uniquely named 0700 directory inside the pinned
// directory, writes its `*` .gitignore exclusively, and returns a pin on the
// new directory with its name. On a failure it removes only what it created.
// See scratch.go for why the .gitignore comes first.
//
// Everything is relative to a descriptor, for the reason dirPin exists: the
// directory is created with mkdirat against d, opened with openat against d
// (O_NOFOLLOW, O_DIRECTORY, so a name swapped for a symlink or a file between
// the two calls is refused), and the .gitignore is created with openat
// against the new directory's own descriptor. MakeScratchDir, which takes
// paths, is the --sops work directory's version of the same steps.
//
// Between mkdirat and openat the name could be replaced by another directory.
// So the opened directory must be empty, or it is not safely the one just
// made, and it is left alone. There is deliberately no owner check. Comparing
// the owner to this process's uid refuses every write on filesystems that
// report another owner for new entries (sshfs or FUSE without idmap, NFS with
// root_squash or all_squash, vfat or exFAT mounted with uid=), and comparing
// it to the parent directory's owner has the same failure on a squashing
// NFS export. What either would add is small: only a process that can write
// the target's directory can swap the entry, and it can already replace the
// target itself. What matters is that nothing sits in the directory before
// the .gitignore, which the empty check and the O_EXCL create establish.
func (d *dirPin) mkScratchDir(prefix string) (*dirPin, string, error) {
	buf := make([]byte, tempNameBytes)
	name := ""
	for attempt := 0; attempt < 10 && name == ""; attempt++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, "", fmt.Errorf("generate a scratch directory name: %w", err)
		}
		candidate := prefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
		err := unix.Mkdirat(d.fd, candidate, scratchDirMode)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		name = candidate
	}
	if name == "" {
		return nil, "", errors.New("could not create a uniquely named scratch directory")
	}
	scratchDirMade(name)
	fd, err := unix.Openat(d.fd, name, dirFlags, 0)
	if err != nil {
		// rmdir, which fails on anything that is not an empty directory, so
		// it can only remove the one made above.
		_ = unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
		return nil, "", err
	}
	sub := &dirPin{fd: fd}
	// Before the .gitignore exists, nothing in the directory is this
	// process's, so a failure removes only the directory, and only if empty.
	abandon := func(err error) (*dirPin, string, error) {
		sub.close()
		_ = unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
		return nil, "", err
	}
	names, err := sub.names()
	if err != nil {
		return abandon(fmt.Errorf("list the new scratch directory: %w", err))
	}
	if len(names) != 0 {
		return abandon(errors.New("the new scratch directory is not empty"))
	}
	// mkdirat's mode passes through umask, which can only narrow 0700, but an
	// unusual umask can narrow it past what forgectl itself needs to write.
	if err := unix.Fchmod(fd, scratchDirMode); err != nil {
		return abandon(err)
	}
	// O_EXCL: an EEXIST here is a file this process did not create, and it is
	// never unlinked.
	scratchIgnoreCreating(name)
	ignoreFile, err := privdir.OpenFile(fd, ScratchIgnoreName, unix.O_EXCL|unix.O_WRONLY|unix.O_CREAT, 0o600)
	if err != nil {
		return abandon(err)
	}
	if err := writeAndClose(ignoreFile, []byte(ScratchIgnore)); err != nil {
		_ = d.removeScratchDir(sub, name)
		return nil, "", err
	}
	return sub, name, nil
}

// unlinkScratchEntry unlinks one entry this process created in a scratch
// directory. It is a variable only so tests can make one unlink fail, the way
// EIO or a read-only remount would, and prove the .gitignore outlives it.
var unlinkScratchEntry = func(sub *dirPin, name string) error { return sub.remove(name) }

// removeScratchDir tears down the scratch directory name, which sub pins, and
// releases sub. It unlinks each of own, the entries this process created
// there, then applies the teardown rule (scratchIgnoreRemovable): the
// .gitignore goes last, and only when nothing else is left. If anything is,
// an own entry whose unlink failed or something this process never made, the
// .gitignore and the directory stay, so a stranded plaintext stays ignored by
// git and the next write's leftover scan refuses on it.
func (d *dirPin) removeScratchDir(sub *dirPin, name string, own ...string) error {
	defer sub.close()
	for _, n := range own {
		_ = unlinkScratchEntry(sub, n)
	}
	names, err := sub.names()
	if err != nil {
		return err
	}
	if !scratchIgnoreRemovable(names) {
		return errScratchNotEmpty
	}
	// The rule above is the only gate: nothing below checks again.
	if err := sub.remove(ScratchIgnoreName); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	scratchIgnoreGoneAt(sub)
	return afterScratchRmdir(rmdirScratchAt(d, name), func() (*os.File, error) {
		return privdir.OpenFile(sub.fd, ScratchIgnoreName, unix.O_EXCL|unix.O_WRONLY|unix.O_CREAT, 0o600)
	})
}

// rmdirScratchAt removes the emptied scratch directory name inside d. It is a
// variable only so a test can make the rmdir fail; see rmdirScratch.
var rmdirScratchAt = func(d *dirPin, name string) error {
	return unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
}

// scratchIgnoreGoneAt is the descriptor teardown's scratchIgnoreGone seam
// (scratch.go): the .gitignore inside sub is unlinked and the directory is
// about to be removed. A no-op in production.
var scratchIgnoreGoneAt = func(sub *dirPin) {}

// renameFrom moves from, inside the scratch directory sub pins, to to, inside
// d. Both are descriptors on directories of the same parent filesystem, so
// renameat(2) is atomic here exactly as rename is.
func (d *dirPin) renameFrom(sub *dirPin, from, to string) error {
	return unix.Renameat(sub.fd, from, d.fd, to)
}
