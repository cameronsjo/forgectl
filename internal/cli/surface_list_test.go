//go:build unix

package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/backend"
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
