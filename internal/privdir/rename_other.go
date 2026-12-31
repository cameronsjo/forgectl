//go:build !unix

package privdir

// RenameNoReplace is unavailable off Unix.
func RenameNoReplace(int, string, int, string, bool) error { return ErrUnsupported }

// LinkUnlinkAt is unavailable off Unix.
func LinkUnlinkAt(int, string, int, string, func(int, string, int) error) error {
	return ErrUnsupported
}
