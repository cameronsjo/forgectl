package herdr

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

type fakeInfo struct{ mode fs.FileMode }

func (fakeInfo) Name() string                { return "herdr.sock" }
func (fakeInfo) Size() int64                 { return 0 }
func (f fakeInfo) Mode() fs.FileMode         { return f.mode }
func (fakeInfo) ModTime() time.Time          { return time.Time{} }
func (fakeInfo) IsDir() bool                 { return false }
func (fakeInfo) Sys() any                    { return nil }
func statSocket(string) (fs.FileInfo, error) { return fakeInfo{mode: fs.ModeSocket}, nil }

func envOf(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

var inPane = map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": "/run/herdr.sock"}

func TestSessionGate(t *testing.T) {
	for name, tt := range map[string]struct {
		env  map[string]string
		stat func(string) (fs.FileInfo, error)
	}{
		"HERDR_ENV unset":          {map[string]string{"HERDR_SOCKET_PATH": "/run/herdr.sock"}, statSocket},
		"HERDR_ENV empty":          {map[string]string{"HERDR_ENV": "", "HERDR_SOCKET_PATH": "/run/herdr.sock"}, statSocket},
		"HERDR_ENV not 1":          {map[string]string{"HERDR_ENV": "0", "HERDR_SOCKET_PATH": "/run/herdr.sock"}, statSocket},
		"socket path unset":        {map[string]string{"HERDR_ENV": "1"}, statSocket},
		"socket path empty":        {map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": ""}, statSocket},
		"socket path unreadable":   {inPane, func(string) (fs.FileInfo, error) { return nil, os.ErrNotExist }},
		"socket path not a socket": {inPane, func(string) (fs.FileInfo, error) { return fakeInfo{mode: 0o644}, nil }},
	} {
		t.Run(name, func(t *testing.T) {
			if err := checkSession(envOf(tt.env), tt.stat); !errors.Is(err, ErrNotInSession) {
				t.Fatalf("err = %v, want ErrNotInSession", err)
			}
		})
	}
}

func TestSessionGateStatFailureKeepsItsCause(t *testing.T) {
	stat := func(string) (fs.FileInfo, error) { return nil, os.ErrPermission }
	err := checkSession(envOf(inPane), stat)
	if !errors.Is(err, ErrNotInSession) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want both ErrNotInSession and the stat error", err)
	}
}

func TestCheckSessionThroughTheRealStat(t *testing.T) {
	dir, err := os.MkdirTemp("", "hp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "h.sock")
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	env := envOf(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": sock})
	if err := CheckSession(env); err != nil {
		t.Fatalf("CheckSession with a real socket: %v", err)
	}
	notASocket := filepath.Join(dir, "plain")
	if err := os.WriteFile(notASocket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env = envOf(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": notASocket})
	if err := CheckSession(env); !errors.Is(err, ErrNotInSession) {
		t.Fatalf("CheckSession with a regular file: err = %v, want ErrNotInSession", err)
	}
}

func TestCheckSessionRunsNoHerdrAndSeesTheGate(t *testing.T) {
	if err := checkSession(envOf(inPane), statSocket); err != nil {
		t.Errorf("checkSession in a pane: %v", err)
	}
	if err := checkSession(envOf(map[string]string{}), statSocket); !errors.Is(err, ErrNotInSession) {
		t.Errorf("checkSession outside a pane: err = %v, want ErrNotInSession", err)
	}
	env := envOf(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": "/nonexistent/herdr.sock"})
	if err := CheckSession(env); !errors.Is(err, ErrNotInSession) {
		t.Errorf("CheckSession with a dead socket: err = %v, want ErrNotInSession", err)
	}
}

func TestCheckSessionQuotesAndCapsTheSocketPath(t *testing.T) {
	sock := "/run/" + strings.Repeat("a", 2*termsafe.PathEchoMaxRunes) + "\x1b[31m/herdr.sock"
	env := envOf(map[string]string{"HERDR_ENV": "1", "HERDR_SOCKET_PATH": sock})
	for name, stat := range map[string]func(string) (fs.FileInfo, error){
		"unreadable": func(p string) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrPermission}
		},
		"not a socket": func(string) (fs.FileInfo, error) { return fakeInfo{}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			err := checkSession(env, stat)
			if !errors.Is(err, ErrNotInSession) {
				t.Fatalf("err = %v, want ErrNotInSession", err)
			}
			msg := err.Error()
			if strings.Contains(msg, sock) || strings.Contains(msg, "\x1b") {
				t.Errorf("the socket path reached the message raw: %q", msg)
			}
			if !strings.Contains(msg, termsafe.QuotePath(sock)) {
				t.Errorf("message %q does not carry the capped, quoted socket path", msg)
			}
		})
	}
}
