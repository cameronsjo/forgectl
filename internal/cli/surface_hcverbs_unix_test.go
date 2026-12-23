//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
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
		sock: filepath.Join(dir, "s", "herdr-core", "default", "default.sock")}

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
"get "*) echo '{"address":"t8","created_ms":` + strconv.FormatInt(f.recordedCreateMS, 10) + `,"state":"live","turn":1,"status":{"state":"idle","app":"claude-code"},"labels":{"forgectl.surface":"` + f.ownershipLabel + `"}}' ;;
"read --json --lines "*) cat '` + f.history + `' ;;
"read --json -- t8") cat '` + f.screen + `' ;;
"kill "*|"rm "*) echo '{}' ;;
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

func (f *hcVerbFixture) reads(history, screen bool) {
	f.t.Helper()
	for path, complete := range map[string]bool{f.history: history, f.screen: screen} {
		reply, err := json.Marshal(map[string]any{"complete": complete, "text": hcFixture("claude-ready-acceptedits")}) //nolint:forbidigo // a test fixture file, never a terminal
		if err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, reply, 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
}

// run runs one verb on the fixture's repository and returns its stdout, its
// error, and the hc calls it made.
func (f *hcVerbFixture) run(build func(module.Deps) *cobra.Command, args ...string) (string, error, string) {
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
	return out.String(), err, string(calls)
}

// TestReadyAcceptsAnIncompleteHistory pins forgectl#1471 at the command: ready
// passes on a complete screen when hc cannot return the history, and still
// fails when it cannot return the screen. wait and read, which look for a
// REPORT line, keep needing the history.
func TestReadyAcceptsAnIncompleteHistory(t *testing.T) {
	f := newHcVerbFixture(t)
	readyArgs := []string{"w", "--timeout", "1ms", "--interval", "1s", "--json"}

	f.reads(false, true)
	if out, err, _ := f.run(newSurfaceReadyCmd, readyArgs...); err != nil || !strings.Contains(out, `"state": "ready"`) {
		t.Fatalf("incomplete history: ready = %v\n%s", err, out)
	}
	if out, err, _ := f.run(newSurfaceWaitCmd, readyArgs...); err == nil || !strings.Contains(out, "incomplete screen") {
		t.Fatalf("incomplete history: wait = %v, want unreadable\n%s", err, out)
	}
	if out, err, _ := f.run(newSurfaceReadCmd, "w", "--report"); err == nil || !strings.Contains(err.Error(), "incomplete screen") {
		t.Fatalf("incomplete history: read --report = %v, want unreadable\n%s", err, out)
	}
	f.reads(false, false)
	if out, err, _ := f.run(newSurfaceReadyCmd, readyArgs...); err == nil || !strings.Contains(out, "incomplete screen") {
		t.Fatalf("incomplete screen: ready = %v, want unreadable\n%s", err, out)
	}
}
