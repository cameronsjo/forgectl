//go:build unix

package cli

import (
	"os"
	"syscall"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// openGitMeta opens a .git pointer or HEAD read-only without following a
// symlink and without blocking via privdir.OpenNoBlock.
func openGitMeta(path string) (*os.File, error) {
	return privdir.OpenNoBlock(path, true)
}

// ownedByMe reports whether info names a file this process's user owns —
// git's safe.directory default. Unknown ownership is treated as not owned.
func ownedByMe(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
