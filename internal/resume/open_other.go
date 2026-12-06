//go:build !unix

package resume

import "os"

// openNonblock is a plain open off unix, where there is no O_NONBLOCK open.
// A named pipe at a transcript path on Windows is not guarded (the same
// residual internal/history records).
func openNonblock(path string) (*os.File, error) {
	return os.Open(path) // #nosec G304 -- resolved under the caller's own ~/.claude
}
