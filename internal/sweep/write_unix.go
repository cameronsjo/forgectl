//go:build unix

package sweep

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/attention"
	"github.com/cameronsjo/forgectl/internal/privdir"
)

const (
	leafName     = "sweep.json"
	fileMode     = 0o600
	newDirMode   = 0o700
	ancestorMode = 0o755
	spoolParent  = "cadence"
)

// Write replaces <stateBase>/cadence/sweep.json with data atomically via
// privdir.PinDirPath and privdir.WriteAtomicAt.
func Write(stateBase string, data []byte) error {
	if !filepath.IsAbs(stateBase) {
		return errors.New("sweep: the state directory must be an absolute path")
	}
	fd, err := openParent(filepath.Join(filepath.Clean(stateBase), spoolParent))
	if err != nil {
		return err
	}
	defer unix.Close(fd) //nolint:errcheck // synced inside WriteAtomicAt

	if err := privdir.WriteAtomicAt(fd, leafName, data, privdir.AtomicOpts{Perm: fileMode}); err != nil {
		return fmt.Errorf("sweep: write %s: %w", leafName, err)
	}
	return nil
}

func openParent(dir string) (int, error) {
	fd, err := privdir.PinDirPath(dir, true, 0o022, 0)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), ancestorMode); err != nil {
			return -1, fmt.Errorf("sweep: create the state directory: %w", err)
		}
		if err := unix.Mkdir(dir, newDirMode); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, fmt.Errorf("sweep: create %s: %w", dir, err)
		}
		fd, err = privdir.PinDirPath(dir, true, 0o022, 0)
	}
	if err == nil {
		return fd, nil
	}
	var pe *privdir.PermError
	switch {
	case errors.Is(err, privdir.ErrSymlink), errors.Is(err, privdir.ErrNotADirectory):
		return -1, fmt.Errorf("sweep: %s is a symlink or not a directory; refusing to write there", dir)
	case errors.Is(err, privdir.ErrWrongOwner):
		return -1, fmt.Errorf("sweep: %s is not yours; refusing to write there", dir)
	case errors.As(err, &pe):
		return -1, fmt.Errorf("sweep: %s is writable by others (mode %04o); fix it with chmod go-w", dir, pe.Mode)
	default:
		return -1, fmt.Errorf("sweep: open %s: %w", dir, err)
	}
}

// Path is where Write puts the ledger, for messages.
func Path(stateBase string) string { return attention.SweepPath(stateBase) }
