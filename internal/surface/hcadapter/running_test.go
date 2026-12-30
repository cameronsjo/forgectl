//go:build unix

package hcadapter

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// TestForWorkerNeverStartsACore pins forgectl#1448: hc starts a core when none
// answers, so a worker's adapter runs no hc command at all unless a core
// listens for this environment, and says which core is missing.
func TestForWorkerNeverStartsACore(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "fw") // short: a socket path has about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listen := func(name string) string {
		path := filepath.Join(dir, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return path
	}
	up, other, down := listen("up.sock"), listen("other.sock"), filepath.Join(dir, "down.sock")
	named := listen("default.sock") // the selected session's name, at a path hc is not told of

	for name, tc := range map[string]struct {
		socket   string // recorded at launch
		env      string // HC_SOCKET now
		terminal string // HC_TERMINAL_SOCKET now, with env then under XDG_RUNTIME_DIR
		changed  bool   // the environment's selection is not the launch's
		coreID   string // the core that answers hc, "core1" being the worker's
		want     error
		runs     bool // hc may run
	}{
		"recorded core is up":                         {socket: up, env: up, coreID: "core1", runs: true},
		"recorded core up at a path only it knew":     {socket: up, env: down, coreID: "core1", runs: true},
		"recorded core is down":                       {socket: down, env: down, coreID: "core1", want: ErrCoreNotRunning},
		"recorded socket moved, same core":            {socket: down, env: up, coreID: "core1", runs: true},
		"recorded core is down, another answers":      {socket: down, env: other, changed: true, coreID: "core2", runs: true, want: ErrCoreNotRunning},
		"only the caller's own terminal's core is up": {socket: down, env: down, terminal: named, coreID: "core1", want: ErrCoreNotRunning},
		"recorded core is up, environment elsewhere":  {socket: up, env: down, changed: true, coreID: "core1", want: ErrCoreElsewhere},
		"environment changed, still the same core":    {socket: up, env: other, changed: true, coreID: "core1", runs: true},
		"old row, a core answers":                     {env: up, coreID: "core1", runs: true},
		"old row, no core":                            {env: down, coreID: "core1", want: ErrCoreNotRunning},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a, err := New(f.runner(), "/usr/local/bin/hc", func(k string) string {
				switch {
				case tc.terminal != "" && k == "HC_TERMINAL_SOCKET":
					return tc.terminal
				case tc.terminal == "" && k == "HC_SOCKET":
					return tc.env
				}
				return ""
			})
			if err != nil {
				t.Fatal(err)
			}
			ref := startWorker(t, f, a)
			f.coreID, f.verbs = tc.coreID, nil
			selection := a.SelectionDigest()
			if tc.changed {
				selection = "00112233445566778899aabbccddeeff"
			}
			w := a.ForWorker(tc.socket, selection)

			if _, err := w.WorkerStatus(t.Context(), ref); !errors.Is(err, tc.want) || (tc.want != nil && !errors.Is(err, ErrUnreadable)) {
				t.Errorf("WorkerStatus = %v, want %v", err, tc.want)
			}
			probe := w.Probe(t.Context(), ref)
			if cause, _ := probe.Cause(); CoreDown(cause) != tc.want { //nolint:errorlint // CoreDown returns the sentinel itself
				t.Errorf("Probe cause = %v, want %v", CoreDown(cause), tc.want)
			}
			if tc.want == nil && probe.State() != backend.ProbePresent {
				t.Errorf("Probe = %v, want present", probe.State())
			}
			res := w.Close(t.Context(), ref)
			if tc.want != nil && res.State() != backend.CloseUnreadable {
				t.Errorf("Close = %v, want unreadable", res.State())
			}
			if ran := len(f.verbs) > 0; ran != tc.runs {
				t.Errorf("hc ran %q, want any = %v", f.verbs, tc.runs)
			}
		})
	}
}

// TestForWorkerCanceledIsNotCoreDown: a connect cut short proves nothing, so a
// canceled call is not reported as a core that is down.
func TestForWorkerCanceledIsNotCoreDown(t *testing.T) {
	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a := newTestAdapter(t, f, "")
	ref := startWorker(t, f, a)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.ForWorker("", "").WorkerStatus(ctx, ref); !errors.Is(err, ErrUnreadable) || CoreDown(err) != nil {
		t.Fatalf("canceled = %v, want unreadable and no word on the core", err)
	}
}

// TestForWorkerIgnoresACoreHcWillNotReach: with XDG_STATE_HOME set, hc does not
// fall back to HOME, so a core there does not keep hc from starting another.
func TestForWorkerIgnoresACoreHcWillNotReach(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "ho")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if err := listenUnixTemp(t, filepath.Join(home, ".local", "state", "herdr-core", "default", "default.sock")); err != nil {
		t.Fatal(err)
	}
	for state, want := range map[string]error{"": nil, filepath.Join(home, "scratch"): ErrCoreNotRunning} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		a, err := New(f.runner(), "/usr/local/bin/hc", func(k string) string {
			return map[string]string{"HOME": home, "XDG_STATE_HOME": state}[k]
		})
		if err != nil {
			t.Fatal(err)
		}
		ref := startWorker(t, f, a)
		f.verbs = nil
		if _, err := a.ForWorker("", "").WorkerStatus(t.Context(), ref); !errors.Is(err, want) || (want != nil && len(f.verbs) > 0) {
			t.Errorf("XDG_STATE_HOME=%q: %v, hc ran %q; want %v", state, err, f.verbs, want)
		}
	}
}

// TestCoreAnswersTakesARelativeSocket: only a recorded path must be absolute.
func TestCoreAnswersTakesARelativeSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := listenUnixTemp(t, "rel.sock"); err != nil {
		t.Fatal(err)
	}
	if !CoreAnswers(t.Context(), func(k string) string { return map[string]string{"HC_SOCKET": "rel.sock"}[k] }) {
		t.Fatal("CoreAnswers = false for a live core at a relative HC_SOCKET")
	}
}

// TestListeningSocket: a launch records the socket the selected core listens
// on, and the launcher's HC_TERMINAL_SOCKET when no known path answers.
func TestListeningSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	known := filepath.Join(dir, "herdr-core", "default.sock")
	launcher := filepath.Join(dir, "elsewhere", "default.sock")
	for _, p := range []string{known, launcher} {
		if err := listenUnixTemp(t, p); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"a known path":                 {map[string]string{"XDG_RUNTIME_DIR": dir}, known},
		"a known path comes first":     {map[string]string{"XDG_RUNTIME_DIR": dir, "HC_TERMINAL_SOCKET": launcher}, known},
		"only the launcher's":          {map[string]string{"HC_TERMINAL_SOCKET": launcher}, launcher},
		"the launcher's, not ours":     {map[string]string{"HC_TERMINAL_SOCKET": launcher, "HC_SESSION": "work"}, ""},
		"none":                         {nil, ""},
		"a relative path is no record": {map[string]string{"HC_SOCKET": "default.sock"}, ""},
	} {
		if got := ListeningSocket(t.Context(), func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%s: ListeningSocket = %q, want %q", name, got, tc.want)
		}
	}
}

// TestForWorkerMemoizesCoreAndReadinessAcrossBriefSteps verifies that back-to-back
// ForWorker operations on one worker (`surface brief`'s screen check, Escape,
// re-check, and send) run `hc server status --json` once instead of once per
// step, and re-verify readiness immediately after an unreadable `hc get`.
func TestForWorkerMemoizesCoreAndReadinessAcrossBriefSteps(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "default.sock")
	if err := listenUnixTemp(t, sock); err != nil {
		t.Fatal(err)
	}

	f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
	a, err := New(f.runner(), "/usr/local/bin/hc", func(k string) string {
		if k == "HC_SOCKET" {
			return sock
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := startWorker(t, f, a)
	// Mark the scripted worker idle so PressEscape and SendBrief accept it.
	for addr, raw := range f.terminals {
		f.terminals[addr] = replaceStateWorkingWithIdle(raw)
	}
	f.verbs = nil

	w := a.ForWorker(sock, a.SelectionDigest())
	checked, err := w.WorkerPromptScreen(t.Context(), ref)
	if err != nil {
		t.Fatalf("WorkerPromptScreen 1 = %v", err)
	}
	if err := w.PressEscape(t.Context(), ref, checked); err != nil {
		t.Fatalf("PressEscape = %v", err)
	}
	checked, err = w.WorkerPromptScreen(t.Context(), ref)
	if err != nil {
		t.Fatalf("WorkerPromptScreen 2 = %v", err)
	}
	if _, err := w.SendBrief(t.Context(), ref, "continue", checked); err != nil {
		t.Fatalf("SendBrief = %v", err)
	}

	servers := 0
	for _, v := range f.verbs {
		if v == "server" {
			servers++
		}
	}
	if servers != 1 {
		t.Fatalf("verbs = %v (server count = %d), want 1 server status call across brief sequence", f.verbs, servers)
	}
}

func replaceStateWorkingWithIdle(raw string) string {
	const old = `"status":{"state":"working"`
	const idle = `"status":{"state":"idle"`
	for i := 0; i+len(old) <= len(raw); i++ {
		if raw[i:i+len(old)] == old {
			return raw[:i] + idle + raw[i+len(old):]
		}
	}
	return raw
}
