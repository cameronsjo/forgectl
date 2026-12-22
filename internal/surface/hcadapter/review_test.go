//go:build unix

package hcadapter

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestCoreAnswers_OnlyForTheSelectedListeningCore: `pr list` runs hc only after
// this says yes, because any hc command starts a core when none runs.
func TestCoreAnswers_OnlyForTheSelectedListeningCore(t *testing.T) {
	dir, err := os.MkdirTemp("", "ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listen := func(name string) (string, *net.UnixListener) {
		t.Helper()
		path := filepath.Join(dir, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return path, l
	}
	work, _ := listen("work.sock")
	stale, l := listen("stale.sock")
	l.SetUnlinkOnClose(false)
	_ = l.Close() // the socket stays, with nobody listening

	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"nothing set":                          {nil, false},
		"named socket":                         {map[string]string{"HC_SOCKET": work}, true},
		"a crashed core's socket":              {map[string]string{"HC_SOCKET": stale}, false},
		"this terminal's core is the selected": {map[string]string{"HC_SESSION": "work", "HC_TERMINAL_SOCKET": work}, true},
		"this terminal's core is another":      {map[string]string{"HC_SESSION": "other", "HC_TERMINAL_SOCKET": work}, false},
		"an unusable session name":             {map[string]string{"HC_SESSION": "a b", "HC_TERMINAL_SOCKET": work}, false},
	} {
		if got := CoreAnswers(context.Background(), func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%s: CoreAnswers = %v, want %v", name, got, tc.want)
		}
	}
}

// TestCoreFound_InTheLayoutHcUses: hc keeps each session's socket in a directory
// of its own. From a shell that is not an hc terminal there is no
// HC_TERMINAL_SOCKET, so these paths are the only way to the core.
func TestCoreFound_InTheLayoutHcUses(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "hc") // short: a socket path has about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	state := filepath.Join(home, ".local", "state")
	for _, session := range []string{"default", "work"} {
		path := filepath.Join(state, "herdr-core", session, session+".sock")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"under HOME":                    {map[string]string{"HOME": home}, true},
		"under XDG_STATE_HOME":          {map[string]string{"XDG_STATE_HOME": state}, true},
		"a named session":               {map[string]string{"HOME": home, "HC_SESSION": "work"}, true},
		"a session with no core":        {map[string]string{"HOME": home, "HC_SESSION": "other"}, false},
		"another state dir, no core in": {map[string]string{"XDG_STATE_HOME": home}, false},
	} {
		getenv := func(k string) string { return tc.env[k] }
		if got := CoreAnswers(context.Background(), getenv); got != tc.want {
			t.Errorf("%s: CoreAnswers = %v, want %v", name, got, tc.want)
		}
		if got := CoreSocketExists(getenv); got != tc.want {
			t.Errorf("%s: CoreSocketExists = %v, want %v", name, got, tc.want)
		}
	}
}

func TestLabelReview_RefusesAKeyThatIsNotADigest(t *testing.T) {
	a := &Adapter{}
	for _, key := range []string{"", "short", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", "abcdefghijklmnopqrstuvwxyz23456=", "abcdefghijklmnopqrstuvwxyz2345670"} {
		if err := a.LabelReview(key, false); err == nil || a.labels != nil {
			t.Errorf("LabelReview(%q) = %v, labels %v; want a refusal", key, err, a.labels)
		}
	}
}
