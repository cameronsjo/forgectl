//go:build !unix

package cli

import (
	"os"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

func openGitMeta(path string) (*os.File, error) {
	return privdir.OpenNoBlock(path, true)
}

// ownedByMe has no uid to compare off unix; ownership is not checked there.
func ownedByMe(os.FileInfo) bool { return true }
