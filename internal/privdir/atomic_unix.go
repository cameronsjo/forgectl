//go:build unix

package privdir

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const createTempMaxAttempts = 100

// OpenExclusive creates path exclusively for writing with O_CREAT|O_EXCL|O_NOFOLLOW|O_CLOEXEC
// and sets exact permission bits via fchmod before returning.
func OpenExclusive(path string, perm fs.FileMode) (*os.File, error) {
	if perm == 0 {
		perm = 0o600
	}
	want := uint32(perm.Perm())
	var fd int
	var err error
	for {
		fd, err = unix.Open(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, want)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := unix.Fchmod(fd, want); err != nil {
		_ = unix.Close(fd)
		_ = os.Remove(path)
		return nil, &os.PathError{Op: "fchmod", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil //nolint:gosec // G115: fd >= 0
}

// CreateTempAt creates a fresh exclusive file relative to dirFD using an
// os.CreateTemp-style pattern (replacing the last '*' with 16 hex digits of
// randomness, or appending it when no '*' is present), enforcing O_CREAT|O_EXCL
// |O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC and setting exact permission bits via
// fchmod before returning. When randFn is nil, crypto/rand.Read is used.
func CreateTempAt(dirFD int, pattern string, perm fs.FileMode, randFn func([]byte) (int, error)) (*os.File, string, error) {
	if perm == 0 {
		perm = 0o600
	}
	if randFn == nil {
		randFn = rand.Read
	}
	prefix, suffix := splitTempPattern(pattern)
	flags := unix.O_CREAT | unix.O_EXCL | unix.O_WRONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	want := uint32(perm.Perm())

	for range createTempMaxAttempts {
		var rnd [8]byte
		if _, err := randFn(rnd[:]); err != nil {
			return nil, "", fmt.Errorf("generate random temp suffix: %w", err)
		}
		name := prefix + hex.EncodeToString(rnd[:]) + suffix
		if err := validName(name); err != nil {
			return nil, "", err
		}
		fd, err := createat(unix.Openat, dirFD, name, flags, want)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return nil, "", classifyOpenErr("openat", name, err, true)
		}
		if err := unix.Fchmod(fd, want); err != nil {
			_ = unix.Close(fd)
			_ = unix.Unlinkat(dirFD, name, 0)
			return nil, "", &os.PathError{Op: "fchmod", Path: name, Err: err}
		}
		return os.NewFile(uintptr(fd), name), name, nil //nolint:gosec // G115: fd >= 0
	}
	return nil, "", fmt.Errorf("exhausted %d attempts finding an unused temp name", createTempMaxAttempts)
}

func splitTempPattern(pattern string) (prefix, suffix string) {
	if i := strings.LastIndex(pattern, "*"); i >= 0 {
		return pattern[:i], pattern[i+1:]
	}
	return pattern, ""
}

// WriteAtomicAt writes data to an exclusive temporary sibling in dirFD, fsyncs
// the file (unless opts.NoSync), closes it, atomically renames it over name,
// and fsyncs dirFD (unless opts.NoDirSync).
func WriteAtomicAt(dirFD int, name string, data []byte, opts AtomicOpts) error {
	_, err := writeAtomicAt(dirFD, name, data, opts, false)
	return err
}

func writeAtomicAt(dirFD int, name string, data []byte, opts AtomicOpts, wantStat bool) (fs.FileInfo, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	f, tmpName, err := CreateTempAt(dirFD, "."+name+".tmp-*", perm, nil)
	if err != nil {
		return nil, err
	}
	cleanup := func() {
		_ = unix.Unlinkat(dirFD, tmpName, 0)
	}
	if err := writeAllBytes(f, data); err != nil {
		_ = f.Close()
		cleanup()
		return nil, err
	}
	if !opts.NoSync {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			cleanup()
			return nil, err
		}
	}
	var info fs.FileInfo
	if wantStat {
		info, err = f.Stat()
		if err != nil {
			_ = f.Close()
			cleanup()
			return nil, err
		}
	}
	if err := f.Close(); err != nil {
		cleanup()
		return nil, err
	}
	if err := unix.Renameat(dirFD, tmpName, dirFD, name); err != nil {
		cleanup()
		return nil, &os.LinkError{Op: "renameat", Old: tmpName, New: name, Err: err}
	}
	if !opts.NoDirSync {
		if err := unix.Fsync(dirFD); err != nil {
			return nil, &os.PathError{Op: "fsync", Path: name, Err: err}
		}
	}
	return info, nil
}

// WriteFileAtomic atomically replaces path with data by pinning filepath.Dir(path)
// as a directory descriptor and delegating to WriteAtomicAt.
func WriteFileAtomic(path string, data []byte, opts AtomicOpts) error {
	_, err := writeFileAtomic(path, data, opts, false)
	return err
}

// WriteFileAtomicStat is WriteFileAtomic returning the written temporary file's
// FileInfo (taken via Fstat immediately before Close and Renameat).
func WriteFileAtomicStat(path string, data []byte, opts AtomicOpts) (fs.FileInfo, error) {
	return writeFileAtomic(path, data, opts, true)
}

func writeFileAtomic(target string, data []byte, opts AtomicOpts, wantStat bool) (fs.FileInfo, error) {
	clean := filepath.Clean(target)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if opts.CreateDirPerm != 0 {
		if err := os.MkdirAll(dir, opts.CreateDirPerm); err != nil {
			return nil, err
		}
	}
	var dirFD int
	var err error
	for {
		dirFD, err = unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	defer unix.Close(dirFD) //nolint:errcheck // synced inside writeAtomicAt
	return writeAtomicAt(dirFD, base, data, opts, wantStat)
}

// WriteAtomicInRoot atomically replaces relPath inside root using an O_EXCL
// sibling temporary file, fsyncing the file before root.Rename and syncing the
// containing directory inside root afterwards.
func WriteAtomicInRoot(root *os.Root, relPath string, data []byte, opts AtomicOpts) error {
	perm := opts.Perm
	if perm == 0 {
		perm = 0o600
	}
	var tmp string
	var f *os.File
	for range createTempMaxAttempts {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return fmt.Errorf("generate random temp suffix: %w", err)
		}
		candidate := relPath + ".forgectl-tmp-" + hex.EncodeToString(rnd[:])
		opened, err := root.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm.Perm())
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		tmp = candidate
		f = opened
		break
	}
	if f == nil {
		return fmt.Errorf("exhausted %d attempts finding an unused temp name", createTempMaxAttempts)
	}
	cleanup := func() { _ = root.Remove(tmp) }
	if err := f.Chmod(perm.Perm()); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := writeAllBytes(f, data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if !opts.NoSync {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			cleanup()
			return err
		}
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := root.Rename(tmp, relPath); err != nil {
		cleanup()
		return err
	}
	if !opts.NoDirSync {
		parent := path.Dir(filepath.ToSlash(relPath))
		if d, err := root.Open(parent); err == nil {
			syncErr := d.Sync()
			_ = d.Close()
			if syncErr != nil && !errors.Is(syncErr, unix.EINVAL) && !errors.Is(syncErr, unix.ENOTSUP) {
				return syncErr
			}
		}
	}
	return nil
}

// StageTempFile creates an exclusive, descriptor-chmodded, fsynced, and closed
// temporary file in dir holding data, returning its full path so a caller can
// rename multiple staged files in sequence.
func StageTempFile(dir, pattern string, data []byte, perm fs.FileMode) (string, error) {
	var dirFD int
	var err error
	for {
		dirFD, err = unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return "", &os.PathError{Op: "open", Path: dir, Err: err}
	}
	defer unix.Close(dirFD) //nolint:errcheck // read-only directory descriptor

	f, tmpName, err := CreateTempAt(dirFD, pattern, perm, nil)
	if err != nil {
		return "", err
	}
	fullPath := filepath.Join(dir, tmpName)
	cleanup := func() { _ = unix.Unlinkat(dirFD, tmpName, 0) }
	if err := writeAllBytes(f, data); err != nil {
		_ = f.Close()
		cleanup()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return "", err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", err
	}
	return fullPath, nil
}

func writeAllBytes(f *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
