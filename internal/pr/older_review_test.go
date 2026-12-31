package pr

// A record that names no terminal host was written by a build that ran reviews
// in tmux. This build cannot look at tmux, so it lists such a review, says it
// cannot tell whether it runs, lets nothing else wait on it, and never removes
// its record or its workspace.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// olderTmuxID is the identity an older build stored for a running review.
const olderTmuxID = "123\x1f456\x1f@5"

// seedOlder writes ref's record as an older build left it in phase. "" is a
// record from before phases.
func seedOlder(t *testing.T, c *Client, ref Ref, phase Phase, workspace string) string {
	t.Helper()
	bc := Breadcrumb{Workspace: workspace, Ref: ref.String(), Agent: "claude", CreatedAt: time.Now().UTC()}
	if phase != "" {
		bc.Version, bc.Phase, bc.Revision = breadcrumbVersion, phase, 1
	}
	switch phase {
	case PhaseActive:
		bc.WindowID = olderTmuxID
	case PhaseNeedsRepair:
		bc.RepairReason = "window kill timed out (tmux unresponsive)"
	}
	path, err := writeBreadcrumb(c.SessionsDir(), ref, bc)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// startedOlderPhases are the phases in which an older build may have had a
// review running in tmux.
var startedOlderPhases = []Phase{"", PhaseLaunching, PhaseActive, PhaseNeedsRepair}

func TestOlderReview_IsListedAsCouldNotTellAndHidesNothing(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	older := map[string]bool{}
	for i, phase := range startedOlderPhases {
		older[seedOlder(t, c, testRef(i+1), phase, fakeWorkspace(t))] = true
	}
	mine, _, _ := seedActive(t, c, host, testRef(9), StateLive)

	records, unreadable, err := c.List(ctx)
	if err != nil || unreadable != 0 || len(records) != len(older)+1 {
		t.Fatalf("List = %d records, %d unreadable, %v; want every record listed", len(records), unreadable, err)
	}
	states := c.WindowsLive(ctx, records)
	for _, r := range records {
		if r.StartedByOlderForgectl() != older[r.Path()] {
			t.Errorf("%q record: StartedByOlderForgectl = %v", r.Phase(), r.StartedByOlderForgectl())
		}
		want := StateUnknown
		if r.Path() == mine {
			want = StateLive
		}
		if states[r.Path()] != want {
			t.Errorf("%q record: state = %d, want %d", r.Phase(), states[r.Path()], want)
		}
	}
	for _, key := range host.asked {
		if key.Name != mustWindowName(t, testRef(9)) {
			t.Errorf("herdr-core was asked about %q, a review it never had", key.Name)
		}
	}
}

// TestOlderReview_HoldsNoSlotAndBlocksNoLaunch: nothing this build does can
// settle such a record, so one that held a slot, or its PR, would hold it for
// good.
//
// Mutations that turn it red: drop the terminalHost check in
// occupancyFromSnapshot, or the one in recordForRef.
func TestOlderReview_HoldsNoSlotAndBlocksNoLaunch(t *testing.T) {
	ctx := context.Background()
	for _, phase := range append([]Phase{PhasePreparing, PhasePrepared}, startedOlderPhases...) {
		c := hostClient(t, &fakeHost{})
		older := seedOlder(t, c, testRef(1), phase, fakeWorkspace(t))
		if _, live, free, ok := c.Admit(ctx, 1); !ok || live != 0 || free != 1 {
			t.Errorf("%q: Admit = live %d, free %d, ok %v; want the one slot free", phase, live, free, ok)
		}
		path, err := c.Reserve(ctx, testRef(1), 1, PrepareOpts{Agent: "claude"})
		if err != nil || path == older {
			t.Errorf("%q: Reserve of the same PR = %q, %v; want a record of its own", phase, path, err)
		}
		if !exists(older) {
			t.Errorf("%q: the launch removed the older record", phase)
		}
	}
}

// TestOlderReview_IsNotCountedAsRunning keeps the hub's count in step with
// "pr list" and the slots: this build cannot see an older review running.
func TestOlderReview_IsNotCountedAsRunning(t *testing.T) {
	c := hostClient(t, &fakeHost{})
	for i, phase := range append([]Phase{PhasePreparing, PhasePrepared}, startedOlderPhases...) {
		seedOlder(t, c, testRef(i+1), phase, fakeWorkspace(t))
	}
	if running, err := c.PeekRunning(); err != nil || running != 0 {
		t.Errorf("PeekRunning = (%d, %v), want (0, nil)", running, err)
	}
	if _, err := c.Reserve(context.Background(), testRef(99), 1, PrepareOpts{Agent: "claude"}); err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if running, err := c.PeekRunning(); err != nil || running != 1 {
		t.Errorf("PeekRunning with one review of this build = (%d, %v), want (1, nil)", running, err)
	}
}

// TestOlderReview_NoVerbRemovesOrChangesIt is the rule the way out rests on:
// each verb refuses, says this build cannot see tmux, names both ways out with
// the paths to delete, and leaves the record's bytes, the workspace and the
// audit log alone. A record whose workspace is gone is refused too: its window
// may still be open.
func TestOlderReview_NoVerbRemovesOrChangesIt(t *testing.T) {
	ctx := context.Background()
	repair := func(opts RepairOpts) func(*Client, string) error {
		return func(c *Client, path string) error {
			opts.Record, opts.Apply, opts.Yes = path, true, true
			_, err := c.Repair(ctx, opts)
			return err
		}
	}
	verbs := map[string]func(*Client, string) error{
		"attach":   func(c *Client, path string) error { return c.Attach(ctx, path) },
		"teardown": func(c *Client, path string) error { return c.Teardown(ctx, path) },
		"cleanup": func(c *Client, _ string) error {
			report, err := c.Cleanup(ctx, time.Now().UTC().Format("2006-01-02"))
			if report.Discarded != 0 || len(report.Failed) != 1 {
				t.Errorf("cleanup report = %+v, want the one record named as not cleaned up", report)
			}
			return err
		},
		"rollback": repair(RepairOpts{Rollback: true}),
		"forget":   repair(RepairOpts{ForgetIfAbsent: true}),
		"adopt":    repair(RepairOpts{AdoptWindow: true}),
	}
	for verb, act := range verbs {
		for _, phase := range startedOlderPhases {
			for _, workspaceGone := range []bool{false, true} {
				if verb == "attach" && workspaceGone {
					continue // refused earlier, by TestAttachOpen_StaleBreadcrumb's rule
				}
				host := &fakeHost{}
				c := hostClient(t, host)
				ws := fakeWorkspace(t)
				path := seedOlder(t, c, testRef(1), phase, ws)
				before, err := os.ReadFile(path) //nolint:gosec // test-owned temp dir
				if err != nil {
					t.Fatal(err)
				}
				if workspaceGone {
					if err := os.RemoveAll(ws); err != nil {
						t.Fatal(err)
					}
				}

				err = act(c, path)
				if !errors.Is(err, ErrOlderReview) {
					t.Fatalf("%s of a %q record (workspace gone %v) = %v, want ErrOlderReview", verb, phase, workspaceGone, err)
				}
				for _, want := range []string{"tmux", "previous forgectl release", "by hand", path, ws} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s refusal %q does not say %q", verb, err, want)
					}
				}
				after, err := os.ReadFile(path) //nolint:gosec // test-owned temp dir
				if err != nil || !bytes.Equal(before, after) {
					t.Errorf("%s of a %q record changed or removed it: %v", verb, phase, err)
				}
				if exists(ws) == workspaceGone {
					t.Errorf("%s of a %q record removed the workspace", verb, phase)
				}
				if rows := auditRows(t, c); len(rows) != 0 {
					t.Errorf("%s wrote %d audit rows for a refusal", verb, len(rows))
				}
				if len(host.asked) != 0 || len(host.ended) != 0 {
					t.Errorf("%s asked herdr-core about a tmux review: %v %v", verb, host.asked, host.ended)
				}
			}
		}
	}
}

// TestOlderReview_CleanupStillSettlesTheRest: one refused record does not stop
// a sweep.
func TestOlderReview_CleanupStillSettlesTheRest(t *testing.T) {
	host := &fakeHost{}
	c := hostClient(t, host)
	older := seedOlder(t, c, testRef(1), PhaseActive, fakeWorkspace(t))
	mine, _, _ := seedActive(t, c, host, testRef(2), StateFinished)
	report, err := c.Cleanup(context.Background(), time.Now().UTC().Format("2006-01-02"))
	if !errors.Is(err, ErrOlderReview) || report.Discarded != 1 {
		t.Errorf("Cleanup = %+v, %v; want one discarded and the older one reported", report, err)
	}
	if !exists(older) || exists(mine) {
		t.Errorf("older record kept = %v, this build's left = %v", exists(older), exists(mine))
	}
}

// TestOlderReview_ThatNeverStartedCanBeTornDown: a phase before the launch
// proves no window was ever opened, so nothing has to be looked for.
func TestOlderReview_ThatNeverStartedCanBeTornDown(t *testing.T) {
	for _, phase := range []Phase{PhasePreparing, PhasePrepared} {
		c := hostClient(t, &fakeHost{})
		ws := fakeWorkspace(t)
		path := seedOlder(t, c, testRef(1), phase, ws)
		if err := c.Teardown(context.Background(), path); err != nil || exists(path) || exists(ws) {
			t.Errorf("%s: Teardown = %v, record left = %v, workspace left = %v", phase, err, exists(path), exists(ws))
		}
	}
}

func TestOlderReview_RepairReportSaysItCannotLook(t *testing.T) {
	c := hostClient(t, &fakeHost{})
	path := seedOlder(t, c, testRef(1), PhaseLaunching, fakeWorkspace(t))
	report, err := c.Repair(context.Background(), RepairOpts{})
	if err != nil || len(report.Items) != 1 {
		t.Fatalf("Repair = %+v, %v", report, err)
	}
	if it := report.Items[0]; it.WindowLive != nil || !strings.Contains(it.Error, "cannot see") || it.RecordPath != path {
		t.Errorf("item = %+v, want an unknown review and the reason", it)
	}
}

// TestOlderReview_AnUnreadableRecordNamingNoHostIsNeverRemoved: a record this
// build cannot decode and that names no host may be of a review in tmux.
func TestOlderReview_AnUnreadableRecordNamingNoHostIsNeverRemoved(t *testing.T) {
	ctx := context.Background()
	c := hostClient(t, &fakeHost{})
	raw := []byte(`{"ref":"o/r#1","version":3,"phase":"active"}` + "\n")
	path := filepath.Join(c.SessionsDir(), "o-r-1-1.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := c.Repair(ctx, RepairOpts{Record: path, Apply: true, Yes: true, ForgetIfAbsent: true})
	if err == nil || !strings.Contains(err.Error(), "by hand") || !strings.Contains(err.Error(), path) || !exists(path) {
		t.Errorf("set aside = %v, kept = %v; want a refusal with the way out", err, exists(path))
	}
	aside := seedAside(t, c, "o-r-1-2.json", 60*24*time.Hour, raw)
	report, err := c.Prune(ctx, defaultPruneOpts())
	if err != nil || len(report.Items) != 1 || !strings.Contains(report.Items[0].Reason, "by hand") || !exists(aside) {
		t.Errorf("Prune = %+v, %v, kept = %v; want the file kept with the way out", report.Items, err, exists(aside))
	}
}

// TestOlderReview_AShellStillOpensInItsCleanRoom: a shell needs only the
// workspace, whichever version prepared it.
func TestOlderReview_AShellStillOpensInItsCleanRoom(t *testing.T) {
	host := &fakeHost{}
	c := hostClient(t, host)
	path := seedOlder(t, c, testRef(1), PhaseActive, fakeWorkspace(t))
	if err := c.Open(context.Background(), path); err != nil || len(host.shells) != 1 {
		t.Errorf("Open = %v, shells = %v", err, host.shells)
	}
}
