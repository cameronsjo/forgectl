// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package restore

import (
	"errors"
	"os"
)

// ErrLocked reports another restore holding the lock.
var ErrLocked = errors.New("another forgectl resume restore is applying")

// Lock is unsupported off unix, where hc does not run.
func Lock(string) (func(), error) { return nil, errors.New("resume restore needs a unix system") }

func openAppendNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- fixed name under forgectl's own state dir
}

func openTruncNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- name built from a validated kind and UUID
}
