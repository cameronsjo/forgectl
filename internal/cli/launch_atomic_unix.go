//go:build unix

package cli

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

func syncDirectory(path string) error {
	if err := privdir.SyncDir(path); err != nil {
		return fmt.Errorf("sync directory: %w", err)
	}
	return nil
}

func openRegularNoFollow(path string) (*os.File, error) {
	f, err := privdir.OpenRegular(path, privdir.RegularOpts{})
	if err != nil {
		if errors.Is(err, privdir.ErrNotRegular) && !errors.Is(err, unix.EISDIR) && !errors.Is(err, unix.ENXIO) {
			return nil, errConfigDestinationNonRegular
		}
		return nil, err
	}
	return f, nil
}

func pinConfigTemp(f *os.File) (*os.File, error) {
	fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}

func ensureNormalConfigParent(path string, ops configParentOps) ([]string, error) {
	return ensureConfigParentDurable(path, ops)
}
