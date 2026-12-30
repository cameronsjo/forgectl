//go:build unix

package desk

import (
	"os"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// renameNoReplace moves fromSub/file to toSub/file and fails with an error
// matching fs.ErrExist, never replacing it, when toSub/file already exists.
// A missing source fails with fs.ErrNotExist. Both directories are opened
// through the pinned root, so the rename never leaves the desk (forgectl#1157).
func (d *Desk) renameNoReplace(fromSub, toSub, file string) error {
	from, err := d.root.Open(fromSub)
	if err != nil {
		return err
	}
	defer from.Close() //nolint:errcheck // a directory opened for its fd
	to, err := d.root.Open(toSub)
	if err != nil {
		return err
	}
	defer to.Close()                                                                                //nolint:errcheck // a directory opened for its fd
	if err := privdir.RenameNoReplace(int(from.Fd()), file, int(to.Fd()), file, true); err != nil { //nolint:gosec // G115: valid descriptor
		return &os.LinkError{Op: "rename", Old: fromSub + "/" + file, New: toSub + "/" + file, Err: err}
	}
	return nil
}

// unlinkSource removes linkUnlink's source name; tests replace it to exercise
// linkat+unlinkat rollback paths.
var unlinkSource = unix.Unlinkat

// linkUnlink delegates to privdir.LinkUnlinkAt with unlinkSource.
func linkUnlink(fromfd int, from string, tofd int, to string) error {
	return privdir.LinkUnlinkAt(fromfd, from, tofd, to, unlinkSource)
}
