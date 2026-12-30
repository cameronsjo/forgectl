//go:build !unix

package privdir

import (
	"io/fs"
	"os"
	"path/filepath"
)

// OpenNoBlock opens path read-only off Unix, where O_NONBLOCK and O_NOFOLLOW
// are unavailable and the caller re-checks the opened handle.
func OpenNoBlock(path string, _ bool) (*os.File, error) {
	return os.Open(filepath.Clean(path)) //nolint:gosec // G304: caller re-checks handle
}

// OpenRegular opens path read-only off Unix, performing best-effort Lstat/Stat
// symlink and regular-file checks where O_NOFOLLOW and O_NONBLOCK do not exist.
func OpenRegular(path string, opts RegularOpts) (*os.File, error) {
	clean := filepath.Clean(path)
	if !opts.FollowSymlinks {
		info, err := os.Lstat(clean)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, &os.PathError{Op: "open", Path: path, Err: ErrSymlink}
		}
		if !info.Mode().IsRegular() {
			return nil, &os.PathError{Op: "open", Path: path, Err: ErrNotRegular}
		}
	}
	f, err := os.Open(clean) //nolint:gosec // G304: caller-supplied path validated below
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	return f, nil
}

// OpenRegularAt is unavailable off Unix.
func OpenRegularAt(int, string, RegularOpts) (*os.File, error) { return nil, ErrUnsupported }

// OpenInRootNoFollow opens name inside dir off Unix.
func OpenInRootNoFollow(dir *os.Root, name string) (*os.File, error) {
	return dir.OpenFile(name, os.O_RDONLY, 0)
}

// PinDirPath is unavailable off Unix.
func PinDirPath(string, bool, fs.FileMode, fs.FileMode) (int, error) { return -1, ErrUnsupported }

// SyncDir syncs a directory handle off Unix.
func SyncDir(path string) error {
	d, err := os.Open(filepath.Clean(path)) //nolint:gosec // directory sync helper
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
