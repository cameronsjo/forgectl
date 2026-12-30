//go:build unix

package privdir

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// OpenDirRoot opens path as an os.Root without blocking on a FIFO planted at
// path: it first probes path with O_RDONLY|O_DIRECTORY|O_NONBLOCK|O_CLOEXEC
// and keeps the os.OpenRoot handle only if os.SameFile confirms it reached the
// same directory inode.
func OpenDirRoot(path string) (*os.Root, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	probe := os.NewFile(uintptr(fd), path) //nolint:gosec // G115: fd >= 0
	defer func() { _ = probe.Close() }()
	want, err := probe.Stat()
	if err != nil {
		return nil, err
	}
	return PinDirRoot(path, want)
}

func probeChildDir(parent *os.Root, name string, allowIntraRootSymlink bool) (fs.FileInfo, error) {
	f, err := parent.OpenFile(name, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return nil, &os.PathError{Op: "open", Path: name, Err: ErrNotADirectory}
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	reached, err := f.Stat()
	if err != nil || allowIntraRootSymlink {
		return reached, err
	}
	at, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !at.IsDir() {
		return nil, &os.PathError{Op: "open", Path: name, Err: ErrNotADirectory}
	}
	if !os.SameFile(reached, at) {
		return nil, &os.PathError{Op: "open", Path: name, Err: ErrDirRootMoved}
	}
	return reached, nil
}
