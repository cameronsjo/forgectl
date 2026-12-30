//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/ready"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// hcVerbFixture runs the worker verbs whole: a real repository and ledger, one
// launched claude worker "w" at t8, and a stand-in hc on PATH that logs each
// call. Reads that ask for history (--lines) and reads of the screen alone
// answer separately.
type hcVerbFixture struct {
	t                *testing.T
	history, screen  string // files holding each read's reply
	log              string
	sock             string
	repo             string
	stopCore         func()
	ownershipLabel   string
	recordedCreateMS int64
	status           string // file holding the status `hc get` reports
}

func newHcVerbFixture(t *testing.T) *hcVerbFixture {
	t.Helper()
	// Short: a unix socket path has about 100 bytes.
	dir, err := os.MkdirTemp("/tmp", "hv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, k := range []string{"HC_SESSION", "HC_SOCKET", "HC_TERMINAL_SOCKET", "HC_TERMINAL_ID", "XDG_RUNTIME_DIR", "FORGECTL_DRAIN_WORKER"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "s"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "c"))
	realPruneRepo(t)
	f := &hcVerbFixture{t: t, repo: pruneRepo, recordedCreateMS: 1793409108596,
		history: filepath.Join(dir, "history"), screen: filepath.Join(dir, "screen"), log: filepath.Join(dir, "log"),
		sock: filepath.Join(dir, "s", "herdr-core", "default", "default.sock"), status: filepath.Join(dir, "status")}
	f.reports(hcadapter.StatusIdle)

	server, err := backend.FingerprintHcCore("default", "core1")
	if err != nil {
		t.Fatal(err)
	}
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	id, err := backend.NewHcIdentity("t8", f.recordedCreateMS)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := backend.NewHcRef(backend.HcDefaultSessionServer(), server, tag, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ref.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	f.ownershipLabel = ref.OwnershipName()
	seedPruneLedger(t, "w", func(r *worker.Row) {
		r.Stage, r.Harness, r.Ref, r.StartedAt = worker.StageLaunched, "claude", data, time.Now()
		r.Brief = &worker.Brief{Marker: "m1", Count: 1}
	})

	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >>'` + f.log + `'
case "$*" in
"server status --json") echo '{"core":{"id":"core1"}}' ;;
"get "*) echo '{"address":"t8","created_ms":` + strconv.FormatInt(f.recordedCreateMS, 10) + `,"state":"live","turn":1,"status":{"state":"'"$(cat '` + f.status + `')"'","app":"claude-code"},"labels":{"forgectl.surface":"` + f.ownershipLabel + `"}}' ;;
"read --json --lines "*) cat '` + f.history + `' ;;
"read --json -- t8") cat '` + f.screen + `' ;;
"send "*) echo '{"status":"working","turn":2}' ;;
"keys "*|"kill "*|"rm "*) echo '{}' ;;
*) echo "unexpected: $*" >&2; exit 9 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: the stand-in must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.startCore()
	return f
}

// startCore listens where hc keeps the default session's socket.
func (f *hcVerbFixture) startCore() {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.sock), 0o700); err != nil {
		f.t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: f.sock, Net: "unix"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.stopCore = func() { _ = l.Close() }
	f.t.Cleanup(f.stopCore)
}

// reports sets the status hc reports for the worker.
func (f *hcVerbFixture) reports(status string) {
	f.t.Helper()
	if err := os.WriteFile(f.status, []byte(status), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *hcVerbFixture) reads(history, screen bool) {
	f.shows("claude-ready-acceptedits", history, screen)
}

// shows makes both reads return the captured screen named.
func (f *hcVerbFixture) shows(captured string, history, screen bool) {
	f.t.Helper()
	for path, complete := range map[string]bool{f.history: history, f.screen: screen} {
		reply, err := json.Marshal(map[string]any{"complete": complete, "text": hcFixture(captured)}) //nolint:forbidigo // a test fixture file, never a terminal
		if err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, reply, 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
}

// run runs one verb on the fixture's repository and returns its stdout, the hc
// calls it made, and its error.
func (f *hcVerbFixture) run(build func(module.Deps) *cobra.Command, args ...string) (string, string, error) {
	f.t.Helper()
	if err := os.WriteFile(f.log, nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := build(module.Deps{Runner: exec.OSRunner{}})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(append(args, "--repo", f.repo))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(f.t.Context())
	calls, rerr := os.ReadFile(f.log)
	if rerr != nil {
		f.t.Fatal(rerr)
	}
	return out.String(), string(calls), err
}

// TestReadyAcceptsAnIncompleteHistory pins forgectl#1471 at the command: ready
// passes on a complete screen when hc cannot return the history, and still
// fails when it cannot return the screen. wait and read, which look for a
// REPORT line, keep needing the history.
func TestReadyAcceptsAnIncompleteHistory(t *testing.T) {
	f := newHcVerbFixture(t)
	readyArgs := []string{"w", "--timeout", "1ms", "--interval", "1s", "--json"}

	f.reads(false, true)
	if out, _, err := f.run(newSurfaceReadyCmd, readyArgs...); err != nil || !strings.Contains(out, `"state": "ready"`) {
		t.Fatalf("incomplete history: ready = %v\n%s", err, out)
	}
	if out, _, err := f.run(newSurfaceWaitCmd, readyArgs...); err == nil || !strings.Contains(out, "incomplete screen") {
		t.Fatalf("incomplete history: wait = %v, want unreadable\n%s", err, out)
	}
	if out, _, err := f.run(newSurfaceReadCmd, "w", "--report"); err == nil || !strings.Contains(err.Error(), "incomplete screen") {
		t.Fatalf("incomplete history: read --report = %v, want unreadable\n%s", err, out)
	}
	// A history over forgectl's own output limit is one it could not read
	// whole either.
	tooLong := bytes.Repeat([]byte("x"), int(exec.MaxOutputBytes)+1)
	if err := os.WriteFile(f.history, tooLong, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := f.run(newSurfaceReadyCmd, readyArgs...); err != nil || !strings.Contains(out, `"state": "ready"`) {
		t.Fatalf("history over the output limit: ready = %v\n%s", err, out)
	}
	if out, _, err := f.run(newSurfaceWaitCmd, readyArgs...); err == nil {
		t.Fatalf("history over the output limit: wait passed, want unreadable\n%s", out)
	}
	f.reads(false, false)
	if out, _, err := f.run(newSurfaceReadyCmd, readyArgs...); err == nil || !strings.Contains(out, "incomplete screen") {
		t.Fatalf("incomplete screen: ready = %v, want unreadable\n%s", err, out)
	}
}

// TestBriefAcceptsAnIncompleteHistory is the same for brief: it sends on a
// complete screen without the history, and there too refuses a typed draft.
func TestBriefAcceptsAnIncompleteHistory(t *testing.T) {
	f := newHcVerbFixture(t)
	f.shows("claude-typed-unsent", false, true)
	if out, calls, err := f.run(newSurfaceBriefCmd, "w", "carry on"); err == nil || !strings.Contains(err.Error(), "already holds text") || strings.Contains(calls, "send ") {
		t.Fatalf("typed draft: brief = %v, hc calls %q\n%s", err, calls, out)
	}
	f.reads(false, true)
	if out, calls, err := f.run(newSurfaceBriefCmd, "w", "carry on"); err != nil || !strings.Contains(calls, "send ") {
		t.Fatalf("empty prompt: brief = %v, hc calls %q\n%s", err, calls, out)
	}
}

// TestWorkerVerbsNeverStartACore pins forgectl#1448 at the commands: with the
// worker's core down, each verb that reads or closes a worker fails saying so,
// at once, and runs hc not at all, since any hc command would start a core. It
// holds for a row that records its socket and for one from before the field.
func TestWorkerVerbsNeverStartACore(t *testing.T) {
	const why = "is not running where forgectl looked, and forgectl did not start one"
	for name, recorded := range map[string]bool{"recorded socket": true, "old row": false} {
		t.Run(name, func(t *testing.T) {
			f := newHcVerbFixture(t)
			f.reads(true, true)
			selection, err := hcadapter.Selection(os.Getenv)
			if err != nil {
				t.Fatal(err)
			}
			if recorded {
				if err := openPruneLedger(t).Update("w", func(r *worker.Row) { r.HcSocket, r.HcSelection = f.sock, selection }); err != nil {
					t.Fatal(err)
				}
			}
			verbs := map[string]struct {
				build func(module.Deps) *cobra.Command
				args  []string
				state string
				fails bool
			}{
				"ready": {newSurfaceReadyCmd, []string{"w", "--json"}, `"state": "core-not-running"`, true},
				"wait":  {newSurfaceWaitCmd, []string{"w", "--json"}, `"state": "core-not-running"`, true},
				"read":  {newSurfaceReadCmd, []string{"w"}, "", true},
				"brief": {newSurfaceBriefCmd, []string{"w", "carry on", "--json"}, `"outcome": "refused"`, true},
				"keys":  {newSurfaceKeysCmd, []string{"w", "esc", "--json"}, `"outcome": "refused"`, true},
				"list":  {newSurfaceListCmd, []string{"--json"}, `"state": "unreadable"`, false},
				"close": {newSurfaceCloseCmd, []string{"w", "--json"}, `"closed": false`, true},
			}
			// The core is up: the same calls reach hc.
			if out, calls, err := f.run(newSurfaceReadyCmd, "w", "--json"); err != nil || calls == "" {
				t.Fatalf("core up: ready = %v, hc calls %q\n%s", err, calls, out)
			}
			f.stopCore()
			for verb, tc := range verbs {
				start := time.Now()
				out, calls, err := f.run(tc.build, tc.args...)
				if err != nil {
					out += err.Error()
				}
				if (err != nil) != tc.fails || (tc.fails && ExitCode(err) != exitFailed) {
					t.Errorf("%s: err = %v (exit %d), want failure %v", verb, err, ExitCode(err), tc.fails)
				}
				if !strings.Contains(out, why) || !strings.Contains(out, tc.state) {
					t.Errorf("%s: output does not name the core that is down:\n%s", verb, out)
				}
				if calls != "" {
					t.Errorf("%s: ran hc with no core up: %q", verb, calls)
				}
				if took := time.Since(start); took > 10*time.Second {
					t.Errorf("%s: took %s, want to fail at once", verb, took)
				}
			}
			if got := ledgerNames(t); got != "w" {
				t.Errorf("ledger holds %q, want the worker's row kept", got)
			}
		})
	}
}

// TestWaitReadyRidesOutACoreRestart: a core that goes away after the first
// read may be restarting, so the wait goes on, and names the core when it is
// still down at the timeout.
func TestWaitReadyRidesOutACoreRestart(t *testing.T) {
	down := fmt.Errorf("%w: %w", hcadapter.ErrUnreadable, hcadapter.ErrCoreNotRunning)
	loop, _ := scriptedLoop([]func() (ready.Screen, error){screen("booting"), failRead(down), screen("ready")}, byText, time.Minute)
	if got := waitReady(t.Context(), loop); got.State != ready.StateReady {
		t.Fatalf("state %q (%s), want ready after the core came back", got.State, got.Reason)
	}
	loop, _ = scriptedLoop([]func() (ready.Screen, error){screen("booting"), failRead(down)}, byText, 3*time.Second)
	if got := waitReady(t.Context(), loop); got.State != readyStateCoreDown {
		t.Fatalf("state %q (%s), want %q", got.State, got.Reason, readyStateCoreDown)
	}
}

// TestWorkerStepsFindTheCoreSocket: the real launch steps look for the core's
// socket, and say so when a core that just started the worker is at no path
// forgectl knows.
func TestWorkerStepsFindTheCoreSocket(t *testing.T) {
	f := newHcVerbFixture(t)
	var warn bytes.Buffer
	steps := workerSetup{top: f.repo}.steps(module.Deps{Runner: exec.OSRunner{}}, workerSpec{name: "w2"}, "", nil, &warn)
	if got := steps.hcSocket(t.Context()); got != f.sock || warn.Len() > 0 {
		t.Fatalf("hcSocket = %q (%q), want %q and no note", got, warn.String(), f.sock)
	}
	f.stopCore()
	if got := steps.hcSocket(t.Context()); got != "" || !strings.Contains(warn.String(), "socket was not found") {
		t.Fatalf("hcSocket = %q (%q), want none and a note", got, warn.String())
	}
}
