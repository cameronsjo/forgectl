package gitenv

import (
	"os"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

// OpenGitfile opens a gitfile for reading without following a symbolic link at
// it and without blocking (cameronsjo/forgectl#1079).
func OpenGitfile(path string) (*os.File, error) {
	return privdir.OpenNoBlock(path, true)
}
