//go:build unix

package privdir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// OpenNoBlock opens path read-only with O_NONBLOCK|O_CLOEXEC (and O_NOFOLLOW
// when noFollow is true), retrying EINTR, for callers that run their own
// post-open Fstat and os.SameFile comparison against a pre-open Lstat.
func OpenNoBlock(path string, noFollow bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC
	if noFollow {
		flags |= unix.O_NOFOLLOW
	}
	clean := filepath.Clean(path)
	var fd int
	var err error
	for {
		fd, err = unix.Open(clean, flags, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil //nolint:gosec // G115: fd >= 0
}

// OpenRegular opens path read-only without blocking on FIFOs and verifies the
// opened descriptor against opts. When opts.FollowSymlinks is false (the
// default), O_NOFOLLOW refuses a symbolic link at the final path component.
func OpenRegular(path string, opts RegularOpts) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC
	if !opts.FollowSymlinks {
		flags |= unix.O_NOFOLLOW
	}
	var fd int
	var err error
	for {
		fd, err = unix.Open(filepath.Clean(path), flags, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, classifyOpenErr("open", path, err, !opts.FollowSymlinks)
	}
	return finishRegularFD(fd, "open", path, opts)
}

// OpenRegularAt opens a single-component name relative to dirFD read-only
// without blocking on FIFOs and verifies the opened descriptor against opts.
func OpenRegularAt(dirFD int, name string, opts RegularOpts) (*os.File, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	flags := unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC
	if !opts.FollowSymlinks {
		flags |= unix.O_NOFOLLOW
	}
	fd, err := createat(unix.Openat, dirFD, name, flags, 0)
	if err != nil {
		return nil, classifyOpenErr("openat", name, err, !opts.FollowSymlinks)
	}
	return finishRegularFD(fd, "openat", name, opts)
}

func classifyOpenErr(op, path string, err error, noFollow bool) error {
	switch {
	case noFollow && (errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK)):
		return &os.PathError{Op: op, Path: path, Err: errors.Join(ErrSymlink, err)}
	case errors.Is(err, unix.EISDIR), errors.Is(err, unix.ENXIO):
		return &os.PathError{Op: op, Path: path, Err: errors.Join(ErrNotRegular, err)}
	default:
		return &os.PathError{Op: op, Path: path, Err: err}
	}
}

func finishRegularFD(fd int, op, path string, opts RegularOpts) (*os.File, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if err := CheckRegularStat(&st, os.Geteuid(), opts); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: op, Path: path, Err: err}
	}
	if opts.ClearNonblock {
		if err := unix.SetNonblock(fd, false); err != nil {
			_ = unix.Close(fd)
			return nil, &os.PathError{Op: "fcntl", Path: path, Err: err}
		}
	}
	return os.NewFile(uintptr(fd), path), nil //nolint:gosec // G115: fd >= 0 after successful open
}

// CheckRegularStat validates an already-fstat'd descriptor against opts and
// euid. Exported so unit tests can assert uid mismatches without root.
func CheckRegularStat(st *unix.Stat_t, euid int, opts RegularOpts) error {
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return ErrNotRegular
	}
	if opts.RequireOwnUID && int(st.Uid) != euid {
		return ErrWrongOwner
	}
	if opts.RequireSingleLink && st.Nlink != 1 {
		return ErrHardlinked
	}
	perm := fs.FileMode(st.Mode & 0o7777)
	if opts.ForbidPermMask != 0 && perm&opts.ForbidPermMask != 0 {
		return &PermError{Mode: perm}
	}
	return nil
}

// OpenInRootNoFollow opens a single-component name inside dir directly via
// openat(O_RDONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC) on dir's underlying
// descriptor (bypassing os.Root.OpenFile's intra-root symlink resolution) and
// clears O_NONBLOCK before returning. Unlike OpenRegularAt, it leaves post-open
// Fstat classification to callers that distinguish symlink ELOOP from FIFOs.
func OpenInRootNoFollow(dir *os.Root, name string) (*os.File, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	fd, err := createat(unix.Openat, int(d.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) //nolint:gosec // G115: valid descriptor
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "fcntl", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil //nolint:gosec // G115: fd >= 0
}

// PinDirPath opens path as a directory descriptor without following a symlink
// at its final component (O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC|O_RDONLY), verifies
// it is a directory owned by os.Geteuid() when requireOwnUID is true, refuses
// permission bits intersecting forbidPermMask, and optionally narrows broader
// permissions to narrowTo (when narrowTo != 0).
func PinDirPath(path string, requireOwnUID bool, forbidPermMask, narrowTo fs.FileMode) (int, error) {
	var fd int
	var err error
	for {
		fd, err = unix.Open(path, dirOpenFlags, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	switch {
	case errors.Is(err, unix.ENOENT):
		return -1, &os.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EMLINK), errors.Is(err, unix.ENOTDIR):
		return -1, &os.PathError{Op: "open", Path: path, Err: errors.Join(ErrSymlink, err)}
	case err != nil:
		return -1, &os.PathError{Op: "open", Path: path, Err: err}
	}

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "open", Path: path, Err: ErrNotADirectory}
	}
	if requireOwnUID && int(st.Uid) != os.Geteuid() {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "open", Path: path, Err: ErrWrongOwner}
	}
	perm := fs.FileMode(st.Mode & 0o7777)
	if narrowTo != 0 && perm != narrowTo.Perm() {
		if err := unix.Fchmod(fd, uint32(narrowTo.Perm())); err != nil {
			_ = unix.Close(fd)
			return -1, &os.PathError{Op: "fchmod", Path: path, Err: err}
		}
		perm = narrowTo.Perm()
	}
	if forbidPermMask != 0 && perm&forbidPermMask != 0 {
		_ = unix.Close(fd)
		return -1, &os.PathError{Op: "open", Path: path, Err: &PermError{Mode: perm}}
	}
	return fd, nil
}

// SyncDir opens path with O_RDONLY|O_DIRECTORY|O_CLOEXEC (permitting path
// itself to be a symlinked state directory while still requiring it to resolve
// to a directory) and fsyncs the directory descriptor.
func SyncDir(path string) error {
	var fd int
	var err error
	for {
		fd, err = unix.Open(filepath.Clean(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer unix.Close(fd) //nolint:errcheck // read-only directory descriptor
	if err := unix.Fsync(fd); err != nil {
		return &os.PathError{Op: "fsync", Path: path, Err: err}
	}
	return nil
}
