package docs

import (
	"os"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

var (
	errDirRootMoved  = privdir.ErrDirRootMoved
	errNotADirectory = privdir.ErrNotADirectory
)

// openDirRoot delegates to privdir.OpenDirRoot (forgectl#798).
func openDirRoot(path string) (*os.Root, error) {
	return privdir.OpenDirRoot(path)
}

// openChildDirRoot delegates to privdir.OpenChildDirRoot, allowing intra-root
// symlinks that callers compare against their own Lstat (forgectl#798).
func openChildDirRoot(parent *os.Root, name string) (*os.Root, error) {
	child, _, err := privdir.OpenChildDirRoot(parent, name, true)
	return child, err
}
