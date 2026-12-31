package privdir

import (
	"io/fs"
	"os"
)

// PinDirRoot opens path as an os.Root and keeps it only if it is the directory
// want describes. It is the sole direct caller of os.OpenRoot in this package.
func PinDirRoot(path string, want fs.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	got, err := root.Stat(".")
	if err == nil && !os.SameFile(want, got) {
		err = &os.PathError{Op: "open", Path: path, Err: ErrDirRootMoved}
	}
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

// OpenChildDirRoot opens a single-component child directory inside parent as an
// os.Root after a non-blocking directory probe so a FIFO at name cannot stall
// the open, and verifies the opened os.Root still matches the probed directory.
// When allowIntraRootSymlink is false, a symlink at name (even one resolving
// inside parent) is refused with ErrNotADirectory.
func OpenChildDirRoot(parent *os.Root, name string, allowIntraRootSymlink bool) (*os.Root, fs.FileInfo, error) {
	want, err := probeChildDir(parent, name, allowIntraRootSymlink)
	if err != nil {
		return nil, nil, err
	}
	if !want.IsDir() {
		return nil, nil, &os.PathError{Op: "open", Path: name, Err: ErrNotADirectory}
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	got, err := child.Stat(".")
	if err == nil && !os.SameFile(want, got) {
		err = &os.PathError{Op: "open", Path: name, Err: ErrDirRootMoved}
	}
	if err != nil {
		_ = child.Close()
		return nil, nil, err
	}
	return child, got, nil
}
