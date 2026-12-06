//go:build unix

package resume

import (
	"os"

	"golang.org/x/sys/unix"
)

// openNonblock opens path for reading without blocking on a FIFO, then
// clears O_NONBLOCK so reads behave as usual. The caller still owes a
// regular-file check on the returned handle (openRegular does it).
func openNonblock(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "fcntl", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}
