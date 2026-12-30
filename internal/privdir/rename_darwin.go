//go:build darwin

package privdir

import "golang.org/x/sys/unix"

func nativeRenameNoReplace(fromFD int, from string, toFD int, to string) error {
	return unix.RenameatxNp(fromFD, from, toFD, to, unix.RENAME_EXCL)
}
