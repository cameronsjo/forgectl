package herdr

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Environment variables herdr exports into every pane it hosts (measured).
const (
	envSession = "HERDR_ENV"
	envSocket  = "HERDR_SOCKET_PATH"
	envPane    = "HERDR_PANE_ID"
	sessionOn  = "1" // the value of HERDR_ENV inside a pane
)

// ErrNotInSession means the process is not inside a herdr pane, or the
// pane's socket is gone (herdr restarted, or the shell outlived its server).
var ErrNotInSession = errors.New("not inside a herdr session")

// CheckSession reports whether the process is inside a herdr pane whose socket
// exists. It runs no herdr command.
//
// lookupEnv must read the environment herdr's calls will run in. A caller
// that pins a different server by setting HERDR_SOCKET_PATH on its Runner
// passes a lookup that reflects that pin, or the gate checks the wrong socket.
func CheckSession(lookupEnv func(string) (string, bool)) error {
	return checkSession(lookupEnv, os.Stat)
}

func checkSession(lookupEnv func(string) (string, bool), stat func(string) (fs.FileInfo, error)) error {
	if v, ok := lookupEnv(envSession); !ok {
		return fmt.Errorf("%w: %s is not set; run this from a herdr pane", ErrNotInSession, envSession)
	} else if v != sessionOn {
		return fmt.Errorf("%w: %s is %q, want %q; run this from a herdr pane", ErrNotInSession, envSession, v, sessionOn)
	}
	sock, ok := lookupEnv(envSocket)
	if !ok || sock == "" {
		return fmt.Errorf("%w: %s is not set", ErrNotInSession, envSocket)
	}
	info, err := stat(sock)
	if err != nil {
		return fmt.Errorf("%w: %s names %s, which cannot be read: %w", ErrNotInSession, envSocket, termsafe.QuotePath(sock), termsafe.Error(err))
	}
	if info.Mode()&fs.ModeSocket == 0 {
		return fmt.Errorf("%w: %s names %s, which is not a socket", ErrNotInSession, envSocket, termsafe.QuotePath(sock))
	}
	return nil
}
