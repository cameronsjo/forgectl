package drainwork

import (
	"fmt"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/drain"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/workstate"
)

func TestForQueueRow(t *testing.T) {
	closedAt := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	merged := drain.DecideCloser(worker.QueueRow{State: worker.QueueReported}, drain.PRRead{State: drain.PRMerged, Number: 41}, closedAt).Why
	cases := []struct {
		name string
		row  worker.QueueRow
		want workstate.Work
	}{
		{"queued", worker.QueueRow{State: worker.QueueQueued}, workstate.Work{Status: workstate.Queued}},
		{"claimed", worker.QueueRow{State: worker.QueueClaimed}, workstate.Work{Status: workstate.Working}},
		{"launched", worker.QueueRow{State: worker.QueueLaunched}, workstate.Work{Status: workstate.Working}},
		{"needs-you", worker.QueueRow{State: worker.QueueNeedsYou}, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "worker at a prompt or idle with no report"}},
		{"reported, operator verifies", worker.QueueRow{State: worker.QueueReported, Batch: "fixes"}, workstate.Work{Status: workstate.Delivered, On: workstate.Operator, Reason: "review the report and PR"}},
		{"reported, chief of staff verifies", worker.QueueRow{State: worker.QueueReported, Batch: "cos-2026-10-19"}, workstate.Work{Status: workstate.Delivered, On: workstate.ChiefOfStaff, Reason: "review the report and PR"}},
		{"reported, PR closed unmerged", worker.QueueRow{State: worker.QueueReported, Batch: "cos-2026-10-19", PRClosedAt: &closedAt}, workstate.Work{Status: workstate.Delivered, On: workstate.Operator, Reason: "PR closed unmerged; the drain closes the worker after a grace period"}},
		{"failed is not an end", worker.QueueRow{State: worker.QueueFailed}, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "failed: retry or drop"}},
		{"closed after merge", worker.QueueRow{State: worker.QueueClosed, LastError: merged}, workstate.Work{Status: workstate.Resolved, Evidence: "merged PR #41"}},
		{"closed after merge, worktree kept", worker.QueueRow{State: worker.QueueClosed, LastError: merged + "; worktree kept: dirty"}, workstate.Work{Status: workstate.Resolved, Evidence: "merged PR #41"}},
		{"closed unmerged", worker.QueueRow{State: worker.QueueClosed, PRClosedAt: &closedAt, LastError: "PR #41 closed unmerged at …"}, workstate.Work{Status: workstate.Dropped, Reason: "PR closed unmerged"}},
		{"closed by hand", worker.QueueRow{State: worker.QueueClosed, LastError: "the worker's ledger row is gone (surface close removed it)"}, workstate.Work{Status: workstate.Dropped, Reason: "closed with no merge recorded"}},
		{"closed, merge text not at the start", worker.QueueRow{State: worker.QueueClosed, LastError: "note: PR #41 merged; the drain closed the worker"}, workstate.Work{Status: workstate.Dropped, Reason: "closed with no merge recorded"}},
		{"expired", worker.QueueRow{State: worker.QueueExpired}, workstate.Work{Status: workstate.Expired, Reason: "sat queued too long and was never launched"}},
		{"unknown", worker.QueueRow{State: "parked"}, workstate.Work{Status: workstate.Stalled, Reason: "unknown queue state parked"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ForQueueRow(c.row); got != c.want {
				t.Errorf("ForQueueRow = %+v, want %+v", got, c.want)
			}
		})
	}
}

// Every queue state maps to a status, and the queue's own terminal states
// split as the vocabulary says: reported and failed stay open.
func TestForQueueRowEndsOnlyRealEnds(t *testing.T) {
	ends := map[worker.QueueState]bool{worker.QueueClosed: true, worker.QueueExpired: true}
	for _, s := range []worker.QueueState{worker.QueueQueued, worker.QueueClaimed, worker.QueueLaunched, worker.QueueNeedsYou,
		worker.QueueReported, worker.QueueFailed, worker.QueueClosed, worker.QueueExpired} {
		w := ForQueueRow(worker.QueueRow{State: s})
		if w.Status.Ended() != ends[s] {
			t.Errorf("%s: ended = %v, want %v", s, w.Status.Ended(), ends[s])
		}
		if (w.Status == workstate.Blocked || w.Status == workstate.Delivered) != (w.On != "") {
			t.Errorf("%s: on = %q with status %s; on is set exactly for blocked and delivered", s, w.On, w.Status)
		}
	}
}

func TestForDrain(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		pause   string
		waiting int
		want    workstate.Work
		claim   bool
	}{
		{"running", drain.StatusRunning, "", 0, workstate.Work{Status: workstate.Working}, true},
		{"paused on herdr retries itself", drain.StatusPaused, "herdr: socket gone", 2, workstate.Work{Status: workstate.Blocked, On: workstate.System, Reason: "paused: herdr"}, true},
		{"paused on github auth", drain.StatusPaused, "github-auth: bad credentials", 2, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "paused: github-auth"}, true},
		{"one operator pause among system ones", drain.StatusPaused, "github: 502; herdr: gone; config: bad [surface.drain]", 0, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "paused: github, herdr, config"}, true},
		{"a reason holding '; ' adds no kind", drain.StatusPaused, "herdr: dial: refused; retrying", 0, workstate.Work{Status: workstate.Blocked, On: workstate.System, Reason: "paused: herdr"}, true},
		{"unknown pause kind is the operator's", drain.StatusPaused, "quota: spent", 0, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "paused: quota"}, true},
		{"paused with no reason", drain.StatusPaused, "", 0, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "paused"}, true},
		{"stale", drain.StatusStale, "", 0, workstate.Work{Status: workstate.Stalled, Reason: "the drain's last tick is stale"}, true},
		{"stopped with rows waiting", drain.StatusStopped, "", 1, workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "drain stopped with rows waiting"}, true},
		{"stopped with nothing waiting", drain.StatusStopped, "", 0, workstate.Work{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, claim := ForDrain(c.status, c.pause, c.waiting)
			if got != c.want || claim != c.claim {
				t.Errorf("ForDrain = %+v, %v; want %+v, %v", got, claim, c.want, c.claim)
			}
		})
	}
}

// The pause kinds ForDrain parses are the ones drain.Pauses writes.
func TestPauseKindsReadPausesReason(t *testing.T) {
	p := drain.Pauses{}
	p.Set(drain.PauseGitHubAuth, "bad credentials; run gh auth login")
	p.Set(drain.PauseHerdr, "socket: gone")
	got := fmt.Sprint(pauseKinds(p.Reason()))
	if got != "[github-auth herdr]" {
		t.Errorf("pauseKinds(%q) = %s", p.Reason(), got)
	}
}
