//go:build unix

package privdir

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// RenameNoReplace renames from (under fromFD) to to (under toFD) without
// replacing an existing target entry (RENAME_EXCL on Darwin, RENAME_NOREPLACE
// on Linux). When fallbackLink is true and the filesystem or OS does not
// implement exclusive renameat, LinkUnlinkAt is used instead; when fallbackLink
// is false, the unsupported-operation errno is returned directly.
func RenameNoReplace(fromFD int, from string, toFD int, to string, fallbackLink bool) error {
	err := nativeRenameNoReplace(fromFD, from, toFD, to)
	if err != nil && fallbackLink && isUnsupportedRename(err) {
		return LinkUnlinkAt(fromFD, from, toFD, to, unix.Unlinkat)
	}
	return err
}

// LinkUnlinkAt moves from (under fromFD) to to (under toFD) without replacing
// an existing target via linkat(2) followed by unlinkFn(fromFD, from, 0). When
// unlinkFn is nil, unix.Unlinkat is used. If unlinking the source fails while
// the file still carries two links, the newly created destination link is
// rolled back so the entry does not remain visible under both names.
func LinkUnlinkAt(fromFD int, from string, toFD int, to string, unlinkFn func(int, string, int) error) error {
	if unlinkFn == nil {
		unlinkFn = unix.Unlinkat
	}
	if err := unix.Linkat(fromFD, from, toFD, to, 0); err != nil {
		return err
	}
	if err := unlinkFn(fromFD, from, 0); err != nil {
		if errors.Is(err, unix.ENOENT) {
			var st unix.Stat_t
			if serr := unix.Fstatat(toFD, to, &st, unix.AT_SYMLINK_NOFOLLOW); serr == nil && st.Nlink < 2 {
				return nil
			}
		}
		if uerr := unix.Unlinkat(toFD, to, 0); uerr != nil {
			return fmt.Errorf("remove %s after linking it: %w (and the new link could not be removed: %w)", from, err, uerr)
		}
		return fmt.Errorf("remove %s after linking it: %w", from, err)
	}
	return nil
}

func isUnsupportedRename(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP)
}
