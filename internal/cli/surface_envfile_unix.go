//go:build unix

package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// openPrivateFile opens path for reading when it is a regular file, owned by
// this user, that group and others have no access to. The checks run on the
// open descriptor, so the file cannot be swapped after them. O_NONBLOCK keeps
// a FIFO from hanging the open; it is refused as not regular.
func openPrivateFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errors.New("is a symlink; name the file itself")
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := checkPrivateStat(&st, os.Geteuid()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func checkPrivateStat(st *unix.Stat_t, euid int) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return errors.New("is not a regular file")
	case int64(st.Uid) != int64(euid):
		return errors.New("belongs to another user")
	case st.Mode&0o077 != 0:
		return fmt.Errorf("group or others can access it (mode %s); run chmod 600 on it", fs.FileMode(st.Mode&0o777))
	}
	return nil
}
