//go:build unix

package workerwatch

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

var errBriefDirSymlink = errors.New("the brief dir is a symlink")

func openBriefDir(path string) (*os.File, error) {
	fd, err := privdir.PinDirPath(path, false, 0, 0)
	if err != nil {
		if errors.Is(err, privdir.ErrSymlink) || errors.Is(err, privdir.ErrNotADirectory) {
			if info, lerr := os.Lstat(path); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
				return nil, errBriefDirSymlink
			}
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil //nolint:gosec // G115: fd >= 0
}

func openReportAt(dir *os.File, name string) (*os.File, error) {
	f, err := privdir.OpenRegularAt(int(dir.Fd()), name, privdir.RegularOpts{}) //nolint:gosec // G115: descriptor fits int
	if err != nil {
		if errors.Is(err, privdir.ErrNotRegular) {
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
		}
		return nil, err
	}
	return f, nil
}

func statAt(dir *os.File, name string) (fs.FileInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil { //nolint:gosec // G115: descriptor fits int
		return nil, &os.PathError{Op: "stat", Path: name, Err: err}
	}
	mode := fs.FileMode(st.Mode & 0o777)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFDIR:
		mode |= fs.ModeDir
	default:
		mode |= fs.ModeIrregular
	}
	return statInfo{name: name, size: st.Size, mode: mode, mod: time.Unix(st.Mtim.Unix())}, nil
}
