//go:build unix

package workflow

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/privdir"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

type stateDir struct {
	fd   int
	path string
}

// openStateDir resolves, validates, creates (0o700), and descriptor-pins the
// workflow state directory via privdir.PinDirPath (enforcing O_DIRECTORY|
// O_NOFOLLOW|O_CLOEXEC, effective-uid ownership, and 0o700 permissions).
func openStateDir() (*stateDir, error) {
	dir, err := config.WorkflowStateDir()
	if err != nil {
		return nil, err
	}
	if err := guardAndMakeStateDir(dir); err != nil {
		return nil, err
	}
	fd, err := privdir.PinDirPath(dir, true, 0, 0o700)
	if err != nil {
		return nil, fmt.Errorf("open workflow state dir %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	return &stateDir{fd: fd, path: dir}, nil
}

// randRead is the crypto-random source for temp-name suffixes; a package var so
// tests can force guaranteed collisions to exercise the exhaustion branch.
var randRead = rand.Read

func (d *stateDir) createTemp(pattern string) (*os.File, string, error) {
	f, name, err := privdir.CreateTempAt(d.fd, pattern, 0o600, randRead)
	if err != nil {
		return nil, "", err
	}
	return os.NewFile(f.Fd(), filepath.Join(d.path, name)), name, nil
}

func (d *stateDir) writeAtomic(name string, data []byte) error {
	return privdir.WriteAtomicAt(d.fd, name, data, privdir.AtomicOpts{Perm: 0o600})
}

func (d *stateDir) rename(oldName, newName string) error {
	return unix.Renameat(d.fd, oldName, d.fd, newName)
}

func (d *stateDir) remove(name string) error {
	if err := unix.Unlinkat(d.fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

func (d *stateDir) openLock(name string) (*os.File, error) {
	return privdir.OpenLockAt(d.fd, name, 0o600)
}

func (d *stateDir) syncDir() error {
	if err := unix.Fsync(d.fd); err != nil {
		return fmt.Errorf("sync state dir %s: %w", termsafe.QuotePath(d.path), termsafe.Error(err))
	}
	return nil
}

func (d *stateDir) close() error {
	return unix.Close(d.fd)
}
