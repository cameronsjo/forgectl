//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

type fakeProber struct{ result backend.ProbeResult }

func (p fakeProber) Probe(context.Context, backend.Ref) backend.ProbeResult { return p.result }

func TestReconcileRow(t *testing.T) {
	ctx := context.Background()
	const top = "/r"
	listed := map[string]bool{worker.WorktreePath(top, "w"): true}
	unreadable := backend.NewProbeUnreadable(backend.NewStartCause(backend.FailureUnavailable, errors.New("protocol_mismatch")))
	mismatch := backend.NewProbeIdentityMismatch(backend.NewStartCause(backend.FailureIdentityMismatch, errors.New("restarted")))

	cases := map[string]struct {
		row    func(*testing.T) worker.Row
		probe  backend.ProbeResult
		state  string
		orphan bool
	}{
		"present":                            {launchedRow, backend.NewProbePresent(), workerPresent, false},
		"gone is an orphan":                  {launchedRow, backend.NewProbeGone(), workerGone, true},
		"a herdr error is unreadable":        {launchedRow, unreadable, workerUnreadable, false},
		"an identity mismatch is unreadable": {launchedRow, mismatch, workerUnreadable, false},
		"a launch that never finished is an orphan": {
			func(*testing.T) worker.Row { return worker.Row{Name: "w", Stage: worker.StageFailed} },
			backend.NewProbePresent(), workerGone, true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := reconcileRow(ctx, fakeProber{c.probe}, c.row(t), top, listed, time.Unix(1e9, 0))
			if got.State != c.state || got.Orphan != c.orphan {
				t.Fatalf("state %q orphan %v, want %q %v (reason %q)", got.State, got.Orphan, c.state, c.orphan, got.Reason)
			}
			if !got.WorktreePresent {
				t.Fatal("the listed worktree reads as absent")
			}
		})
	}

	// A workspace herdr restored after a restart is present, but the worker
	// in it may be dead (restart) or alive (handoff), and list says so (forgectl#1077).
	t.Run("a restored workspace is present and says to check the worker first", func(t *testing.T) {
		got := reconcileRow(ctx, fakeProber{backend.NewProbePresentRestored()}, launchedRow(t), top, listed, time.Unix(1e9, 0))
		if got.State != workerPresent || !strings.Contains(got.Reason, "herdr agent read") {
			t.Fatalf("state %q reason %q", got.State, got.Reason)
		}
		plain := reconcileRow(ctx, fakeProber{backend.NewProbePresent()}, launchedRow(t), top, listed, time.Unix(1e9, 0))
		if plain.Reason != "" {
			t.Fatalf("a plain present row carries a reason: %q", plain.Reason)
		}
	})

	t.Run("the reference's ids and the session ride along", func(t *testing.T) {
		row := launchedRow(t)
		row.SessionID, row.Transcript = "0f8e2c1a-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "/h/.claude/projects/-r/x.jsonl"
		got := reconcileRow(ctx, fakeProber{backend.NewProbePresent()}, row, top, listed, time.Unix(1e9, 0))
		if got.WorkspaceID == "" || got.PaneID == "" || got.SessionID != row.SessionID || got.Transcript != row.Transcript {
			t.Fatalf("row %+v", got)
		}
	})

	t.Run("hc terminal_id is populated from ref only when present", func(t *testing.T) {
		hcRow := launchedHcRow(t)
		present := reconcileRow(ctx, fakeProber{backend.NewProbePresent()}, hcRow, top, listed, time.Unix(1e9, 0))
		if present.TerminalID != "t7" {
			t.Fatalf("present TerminalID = %q, want t7", present.TerminalID)
		}
		for name, res := range map[string]backend.ProbeResult{
			"gone":       backend.NewProbeGone(),
			"unreadable": unreadable,
			"mismatch":   mismatch,
		} {
			got := reconcileRow(ctx, fakeProber{res}, hcRow, top, listed, time.Unix(1e9, 0))
			if got.TerminalID != "" {
				t.Fatalf("%s TerminalID = %q, want empty", name, got.TerminalID)
			}
		}
	})
}

func TestReconcileRowOrphans(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1e9, 0)
	listed := map[string]bool{}
	closed := launchedRow(t)
	closed.Stage = worker.StageClosed
	cases := map[string]struct {
		row    worker.Row
		probe  backend.ProbeResult
		orphan bool
	}{
		"a closed row is an orphan even while herdr reads it present": {closed, backend.NewProbePresent(), true},
		"a young pending launch is not an orphan":                     {worker.Row{Name: "w", Stage: worker.StagePending, StartedAt: now.Add(-time.Minute)}, backend.NewProbePresent(), false},
		"a stale pending launch is an orphan":                         {worker.Row{Name: "w", Stage: worker.StagePending, StartedAt: now.Add(-time.Hour)}, backend.NewProbePresent(), true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := reconcileRow(ctx, fakeProber{c.probe}, c.row, "/r", listed, now); got.Orphan != c.orphan {
				t.Fatalf("orphan %v, want %v (state %q)", got.Orphan, c.orphan, got.State)
			}
		})
	}
}

// TestReconcileRow_RemovedRexSurface: a saved ledger row naming Rex still
// decodes and lists, and says the surface is no longer supported. No adapter is
// asked about it, so a probe that would call it gone changes nothing.
func TestReconcileRow_RemovedRexSurface(t *testing.T) {
	server, err := backend.Fingerprint(backend.IncarnationInput{Endpoint: "/tmp/rex.sock", Version: "1", Inode: 1})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	id, err := backend.NewRexIdentity("session:01a1db33-daeb-7000-8000-000000000003", "block:01a1db33-daec-7000-8000-000000000005")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := backend.NewRexRef(backend.RexDefaultServer(), server, tag, id)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := ref.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	row := worker.Row{Name: "w", Branch: "feat", Stage: worker.StageLaunched, Ref: encoded}
	got := reconcileRow(context.Background(), fakeProber{backend.NewProbeGone()}, row, "/r", nil, time.Unix(1e9, 0))
	if got.State != workerUnreadable || got.Orphan || !strings.Contains(got.Reason, "rex, is no longer supported") {
		t.Fatalf("state %q orphan %v reason %q", got.State, got.Orphan, got.Reason)
	}
}

// TestReconcileRow_RemovedCmuxSurface: a saved ledger row naming cmux still
// decodes and lists, and says the surface is no longer supported.
func TestReconcileRow_RemovedCmuxSurface(t *testing.T) {
	server, err := backend.Fingerprint(backend.IncarnationInput{Endpoint: "/tmp/cmux.sock", Version: "1", Inode: 1})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	id, err := backend.NewCMuxIdentity("3f2504e0-4f89-41d3-9a0c-0305e82c3301")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []backend.ServerSource{backend.CmuxDefaultServer(), backend.CmuxEnvServer()} {
		ref, err := backend.NewCmuxRef(source, server, tag, id)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := ref.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		row := worker.Row{Name: "w", Branch: "feat", Stage: worker.StageLaunched, Ref: encoded}
		got := reconcileRow(context.Background(), fakeProber{backend.NewProbeGone()}, row, "/r", nil, time.Unix(1e9, 0))
		if got.State != workerUnreadable || got.Orphan || !strings.Contains(got.Reason, "cmux, is no longer supported") {
			t.Fatalf("%s: state %q orphan %v reason %q", source, got.State, got.Orphan, got.Reason)
		}
	}
}

// TestSurfaceList_PrefiltersClosedRowsToTwoHcSpawns verifies Rank 2 at the CLI:
// 13 closed rows whose terminals were removed from hc run only 2 hc processes
// (`server status --json` and `ls --all --json`, down from 26), while a closed
// row whose terminal still exists in `ls --all` is still probed via `hc get`
// and reported as `present` (surface/spec.md:171).
func TestSurfaceList_PrefiltersClosedRowsToTwoHcSpawns(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "sl")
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

	sock := filepath.Join(dir, "s", "herdr-core", "default", "default.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	selection, err := hcadapter.Selection(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	server, err := backend.FingerprintHcCore("default", "core1")
	if err != nil {
		t.Fatal(err)
	}

	makeRef := func(addr string, created int64) ([]byte, string) {
		tag, err := backend.NewRecoveryTag()
		if err != nil {
			t.Fatal(err)
		}
		id, err := backend.NewHcIdentity(addr, created)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := backend.NewHcRef(backend.HcDefaultSessionServer(), server, tag, id)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := ref.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		return raw, ref.OwnershipName()
	}

	for i := 1; i <= 13; i++ {
		raw, _ := makeRef(fmt.Sprintf("t%d", i), int64(1700000000000+i))
		name := fmt.Sprintf("w%02d", i)
		seedPruneLedger(t, name, func(r *worker.Row) {
			r.Stage, r.Harness, r.Ref = worker.StageClosed, "claude", raw
			r.HcSocket, r.HcSelection = sock, selection
			r.StartedAt = time.Now().Add(-time.Hour)
		})
	}

	logFile := filepath.Join(dir, "hc.log")
	lsFile := filepath.Join(dir, "ls.json")
	if err := os.WriteFile(lsFile, []byte(`{"hidden_finished":0,"terminals":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	liveOwnerFile := filepath.Join(dir, "owner")
	if err := os.WriteFile(liveOwnerFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >>'` + logFile + `'
case "$*" in
"server status --json") echo '{"core":{"id":"core1"}}' ;;
"ls --all --json") cat '` + lsFile + `' ;;
"get --json -- t99") echo '{"address":"t99","created_ms":1700000000099,"state":"live","turn":1,"status":{"state":"idle","app":"claude-code"},"labels":{"forgectl.surface":"'"$(cat '` + liveOwnerFile + `')"'"}}' ;;
*) echo '{"error":{"kind":"not_found","message":"gone"}}' >&2; exit 3 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: stand-in executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	runList := func() (listResult, []string) {
		if err := os.WriteFile(logFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd := newSurfaceListCmd(module.Deps{Runner: exec.OSRunner{}})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--repo", pruneRepo, "--json"})
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("surface list = %v\n%s", err, out.String())
		}
		var res listResult
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out.String())
		}
		rawCalls, err := os.ReadFile(logFile) //nolint:gosec // G304: test fixture log path
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(rawCalls)), "\n")
		if len(lines) == 1 && lines[0] == "" {
			lines = nil
		}
		return res, lines
	}

	res, calls := runList()
	if len(res.Workers) != 13 {
		t.Fatalf("workers = %d, want 13", len(res.Workers))
	}
	for _, w := range res.Workers {
		if w.State != workerGone || !w.Orphan {
			t.Errorf("worker %s: state=%q orphan=%v, want gone orphan", w.Name, w.State, w.Orphan)
		}
	}
	if len(calls) != 2 {
		t.Fatalf("13 closed rows spawned %d hc calls %q, want 2 ([server status --json, ls --all --json])", len(calls), calls)
	}

	// Add a 14th StageClosed row whose terminal is still present on hc: StageClosed
	// rows MUST still be probed and reported as present + orphan.
	liveRaw, liveOwner := makeRef("t99", 1700000000099)
	if err := os.WriteFile(liveOwnerFile, []byte(liveOwner), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lsFile, []byte(`{"hidden_finished":0,"terminals":[{"address":"t99"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	seedPruneLedger(t, "w99", func(r *worker.Row) {
		r.Stage, r.Harness, r.Ref = worker.StageClosed, "claude", liveRaw
		r.HcSocket, r.HcSelection = sock, selection
		r.StartedAt = time.Now().Add(-time.Hour)
	})

	res2, calls2 := runList()
	var sawLiveClosed bool
	for _, w := range res2.Workers {
		if w.Name == "w99" {
			sawLiveClosed = true
			if w.State != workerPresent || !w.Orphan || w.TerminalID != "t99" {
				t.Errorf("w99: state=%q orphan=%v term=%q, want present orphan t99", w.State, w.Orphan, w.TerminalID)
			}
		}
	}
	if !sawLiveClosed {
		t.Fatal("w99 missing from surface list")
	}
	if len(calls2) != 3 {
		t.Fatalf("13 gone + 1 live closed rows spawned %d hc calls %q, want 3 (server, ls, get t99)", len(calls2), calls2)
	}
}
