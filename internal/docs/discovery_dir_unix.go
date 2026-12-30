//go:build darwin || linux

package docs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

var (
	errUnsafeDirOwner = errors.New("the docs discovery directory is not owned by this user")
	errUnsafeDirMode  = errors.New("the docs discovery directory is readable by other users")
	errUnsafeDirType  = errors.New("the docs discovery directory path is not a directory")
	errUnsafeRecord   = errors.New("a docs discovery record failed its ownership or type checks")
)

type unixDir struct {
	file *os.File
	fd   int
}

func openDiscoveryDir(path string, create bool) (discoveryDir, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	fd, err := privdir.PinDirPath(path, true, 0o077, 0)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
		case errors.Is(err, privdir.ErrSymlink), errors.Is(err, privdir.ErrNotADirectory):
			return nil, errUnsafeDirType
		case errors.Is(err, privdir.ErrWrongOwner):
			return nil, errUnsafeDirOwner
		case errors.Is(err, privdir.ErrPermTooBroad):
			return nil, errUnsafeDirMode
		default:
			return nil, err
		}
	}
	return &unixDir{file: os.NewFile(uintptr(fd), path), fd: fd}, nil //nolint:gosec // G115: fd >= 0
}

func (d *unixDir) CreateTemp() (discoveryWriteFile, string, error) {
	f, name, err := privdir.CreateTempAt(d.fd, ".tmp-*", 0o600, cryptoRandReader.Read)
	if err != nil {
		return nil, "", err
	}
	return &unixFile{file: f, fd: int(f.Fd())}, name, nil //nolint:gosec // G115: descriptor fits int
}

func (d *unixDir) OpenRecord(name string) (io.ReadCloser, error) {
	f, err := privdir.OpenRegularAt(d.fd, name, privdir.RegularOpts{
		RequireOwnUID:     true,
		RequireSingleLink: true,
		ForbidPermMask:    0o077,
	})
	if err != nil {
		if errors.Is(err, privdir.ErrNotRegular) || errors.Is(err, privdir.ErrWrongOwner) ||
			errors.Is(err, privdir.ErrHardlinked) || errors.Is(err, privdir.ErrPermTooBroad) {
			return nil, errUnsafeRecord
		}
		return nil, err
	}
	return f, nil
}

func (d *unixDir) ReadDir(n int) ([]fs.DirEntry, error) {
	return d.file.ReadDir(n)
}

func (d *unixDir) InstallNoReplace(tempName, finalName string) (error, error) {
	if err := privdir.RenameNoReplace(d.fd, tempName, d.fd, finalName, false); err != nil {
		return nil, err
	}
	return nil, nil
}

func (d *unixDir) Remove(name string) error {
	if err := unix.Unlinkat(d.fd, name, 0); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return fs.ErrNotExist
		}
		return err
	}
	return nil
}

func (d *unixDir) Sync() error  { return unix.Fsync(d.fd) }
func (d *unixDir) Close() error { return d.file.Close() }

type unixFile struct {
	file *os.File
	fd   int
}

func (f *unixFile) Write(p []byte) (int, error)  { return f.file.Write(p) }
func (f *unixFile) Sync() error                  { return f.file.Sync() }
func (f *unixFile) Close() error                 { return f.file.Close() }
func (f *unixFile) Chmod(mode fs.FileMode) error { return unix.Fchmod(f.fd, uint32(mode.Perm())) }
