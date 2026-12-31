//go:build unix

package privdir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func openDir(t *testing.T, path string) int {
	t.Helper()
	fd, err := unix.Open(path, dirOpenFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd
}

// The order macOS can produce: another caller creates the file while this
// one's create is under way, and this one is told ENOENT. It must end up with
// the other caller's file, since a lock on any other inode excludes nobody.
// Mutation: return the first ENOENT from createat.
func TestCreateat_LosesTheCreateRace(t *testing.T) {
	path := t.TempDir()
	dir := openDir(t, path)
	calls := 0
	racing := func(dirFD int, name string, flags int, mode uint32) (int, error) {
		calls++
		if calls > 1 {
			return unix.Openat(dirFD, name, flags, mode)
		}
		if err := os.WriteFile(filepath.Join(path, name), []byte("winner"), 0o600); err != nil {
			t.Fatal(err)
		}
		return -1, unix.ENOENT
	}
	fd, err := createat(racing, dir, "lock", unix.O_RDWR|unix.O_CREAT, 0o600)
	if err != nil {
		t.Fatalf("createat after a lost race: %v", err)
	}
	f := os.NewFile(uintptr(fd), "lock")
	defer f.Close() //nolint:errcheck // read-only use
	got := make([]byte, 6)
	if _, err := f.ReadAt(got, 0); err != nil || string(got) != "winner" {
		t.Errorf("opened %q (%v), want the file the winner made", got, err)
	}
}

// Only a create's ENOENT is worth another try, and not forever.
func TestCreateat_TriesAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags int
		errno unix.Errno
		want  int
	}{
		{"create keeps saying ENOENT", unix.O_RDWR | unix.O_CREAT, unix.ENOENT, createTries},
		{"plain open of an absent name", unix.O_RDONLY, unix.ENOENT, 1},
		{"unwritable directory", unix.O_RDWR | unix.O_CREAT, unix.EACCES, 1},
		{"exclusive create of a taken name", unix.O_RDWR | unix.O_CREAT | unix.O_EXCL, unix.EEXIST, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := createat(func(int, string, int, uint32) (int, error) {
				calls++
				return -1, tc.errno
			}, -1, "lock", tc.flags, 0o600)
			if !errors.Is(err, tc.errno) || calls != tc.want {
				t.Errorf("err = %v after %d opens, want %v after %d", err, calls, tc.errno, tc.want)
			}
		})
	}
}

func TestOpenFile_CreateInARemovedDirectoryIsNotExist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := openDir(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFile(dir, "lock", unix.O_RDWR|unix.O_CREAT, 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}
