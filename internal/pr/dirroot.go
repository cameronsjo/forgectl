package pr

import (
	"io/fs"
	"os"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

var (
	errDirRootMoved  = privdir.ErrDirRootMoved
	errNotADirectory = privdir.ErrNotADirectory
)

func pinDirRoot(path string, want fs.FileInfo) (*os.Root, error) {
	return privdir.PinDirRoot(path, want)
}

func openDirRoot(path string) (*os.Root, error) {
	return privdir.OpenDirRoot(path)
}

func openChildDirRoot(parent *os.Root, name string) (*os.Root, fs.FileInfo, error) {
	return privdir.OpenChildDirRoot(parent, name, false)
}

func openInRootNoFollowNonblock(dir *os.Root, name string) (*os.File, error) {
	return privdir.OpenInRootNoFollow(dir, name)
}
