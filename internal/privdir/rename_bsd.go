//go:build unix && !darwin && !linux

package privdir

import "golang.org/x/sys/unix"

func nativeRenameNoReplace(_ int, _ string, _ int, _ string) error {
	return unix.ENOTSUP
}
