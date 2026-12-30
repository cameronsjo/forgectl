//go:build !unix

package privdir

import (
	"io/fs"
	"os"
)

// OpenDirRoot opens path as an os.Root off Unix, comparing against os.Stat.
func OpenDirRoot(path string) (*os.Root, error) {
	want, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return PinDirRoot(path, want)
}

func probeChildDir(parent *os.Root, name string, allowIntraRootSymlink bool) (fs.FileInfo, error) {
	if allowIntraRootSymlink {
		return parent.Stat(name)
	}
	return parent.Lstat(name)
}
