//go:build !unix

package cli

import (
	"errors"
	"os"
)

func openPrivateFile(string) (*os.File, error) {
	return nil, errors.New("forgectl cannot check who can read a file on this system")
}
