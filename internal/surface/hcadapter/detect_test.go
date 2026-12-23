//go:build unix

package hcadapter

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// TestCoreStateOf: not-running needs every known path proved quiet; a path
// that cannot be checked is unknown, never not-running.
func TestCoreStateOf(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listen := func(name string) (string, *net.UnixListener) {
		path := filepath.Join(dir, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return path, l
	}
	up, _ := listen("work.sock")
	stale, l := listen("stale.sock")
	l.SetUnlinkOnClose(false)
	_ = l.Close()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want CoreState
	}{
		"listening":                 {map[string]string{"HC_SOCKET": up}, CoreRunning},
		"left by a crash":           {map[string]string{"HC_SOCKET": stale}, CoreNotRunning},
		"no such path":              {map[string]string{"HC_SOCKET": filepath.Join(dir, "none")}, CoreNotRunning},
		"not a socket":              {map[string]string{"HC_SOCKET": file}, CoreNotRunning},
		"a path under a file":       {map[string]string{"HC_SOCKET": filepath.Join(file, "x")}, CoreUnknown},
		"another session's core":    {map[string]string{"HC_SESSION": "other", "HC_TERMINAL_SOCKET": up}, CoreNotRunning},
		"unusable session":          {map[string]string{"HC_SESSION": "a b"}, CoreUnknown},
		"no path to look at at all": {nil, CoreUnknown},
	} {
		if got := CoreStateOf(t.Context(), func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestLiveProgram reads the pid only from a live terminal at the address asked
// for.
func TestLiveProgram(t *testing.T) {
	for name, tc := range map[string]struct {
		addr, reply string
		pid         int
		want        error
	}{
		"live":              {"t1", `{"address":"t1","state":"live","pid":4242}`, 4242, nil},
		"finished":          {"t1", `{"address":"t1","state":"finished","pid":4242}`, 0, ErrQueryFailed},
		"no pid":            {"t1", `{"address":"t1","state":"live"}`, 0, ErrQueryFailed},
		"another address":   {"t1", `{"address":"t2","state":"live","pid":4242}`, 0, ErrQueryFailed},
		"gone":              {"t9", "", 0, ErrNoTerminal},
		"not an address":    {"m5/t7", "", 0, ErrBadAddress},
		"looks like a flag": {"--all", "", 0, ErrBadAddress},
	} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		if tc.reply != "" {
			f.terminals["t1"] = tc.reply
		}
		pid, err := newTestAdapter(t, f, "").LiveProgram(t.Context(), tc.addr)
		if pid != tc.pid || !errors.Is(err, tc.want) {
			t.Errorf("%s: %d, %v; want %d, %v", name, pid, err, tc.pid, tc.want)
		}
	}
}

func TestCoreVersion(t *testing.T) {
	if v, err := newTestAdapter(t, &fakeHC{coreID: "core1"}, "").CoreVersion(t.Context()); v != "0.1.15" || err != nil {
		t.Fatalf("CoreVersion = %q, %v", v, err)
	}
	for _, reply := range []string{`{}`, `{"version":""}`, `nope`} {
		run := &exec.FakeSensitiveRunner{RunFunc: func(exec.SensitiveCommand) (exec.SensitiveResult, error) { return ok(reply), nil }}
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		if v, err := a.CoreVersion(t.Context()); v != "" || !errors.Is(err, ErrQueryFailed) {
			t.Errorf("reply %s: %q, %v", reply, v, err)
		}
	}
}
