//go:build unix

package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

var privateEnvFileOpts = privdir.RegularOpts{
	RequireOwnUID:     true,
	RequireSingleLink: true,
	ForbidPermMask:    0o077,
}

// openPrivateFile opens path for reading when it is a single-link regular file,
// owned by this user, that group and others have no access to.
func openPrivateFile(path string) (*os.File, error) {
	f, err := privdir.OpenRegular(path, privateEnvFileOpts)
	if err != nil {
		return nil, mapPrivateFileErr(err)
	}
	return f, nil
}

func checkPrivateStat(st *unix.Stat_t, euid int) error {
	if st.Nlink == 0 {
		cp := *st
		cp.Nlink = 1
		st = &cp
	}
	if err := privdir.CheckRegularStat(st, euid, privateEnvFileOpts); err != nil {
		return mapPrivateFileErr(err)
	}
	return nil
}

func mapPrivateFileErr(err error) error {
	var pe *privdir.PermError
	switch {
	case errors.Is(err, privdir.ErrSymlink):
		return errors.New("is a symlink; name the file itself")
	case errors.Is(err, privdir.ErrNotRegular):
		return errors.New("is not a regular file")
	case errors.Is(err, privdir.ErrWrongOwner):
		return errors.New("belongs to another user")
	case errors.Is(err, privdir.ErrHardlinked):
		return errors.New("has multiple hard links; copy it to a single private file")
	case errors.As(err, &pe):
		return fmt.Errorf("group or others can access it (mode %s); run chmod 600 on it", fs.FileMode(pe.Mode&0o777))
	default:
		return err
	}
}
