package pr

// A `queued` record is what an older build left for a review it deferred.
// Nothing writes or starts one now: it is listed, holds no slot, blocks no
// launch, is replaced by a launch of its ref, and `pr teardown` discards it.

import (
	"context"
	"testing"
	"time"
)

// seedOlderQueuedRecord writes the record an older build's drainer left behind
// after one failed attempt.
func seedOlderQueuedRecord(t *testing.T, c *Client, ref Ref) string {
	t.Helper()
	old := time.Now().UTC().Add(-48 * time.Hour)
	path, err := writeBreadcrumb(c.SessionsDir(), ref, Breadcrumb{
		Ref: ref.String(), Agent: "claude", CreatedAt: old,
		Version: breadcrumbVersion, Phase: PhaseQueued, Revision: 3,
		Attempts: 1, LastError: "gh failed", LastAttempt: old,
	})
	if err != nil {
		t.Fatalf("seed queued record: %v", err)
	}
	return path
}

func onlyRecord(t *testing.T, c *Client) SessionSummary {
	t.Helper()
	summaries, unreadable, err := c.List(context.Background())
	if err != nil || unreadable != 0 || len(summaries) != 1 {
		t.Fatalf("List = %+v, %d, %v; want exactly one record", summaries, unreadable, err)
	}
	return summaries[0]
}

func TestQueuedRecord_IsListedAndHoldsNoSlot(t *testing.T) {
	c := New(capRunner(), WithSessionsDir(t.TempDir()), WithTmuxSession("forgectl"))
	seedOlderQueuedRecord(t, c, testRef(1))

	if s := onlyRecord(t, c); s.Phase() != PhaseQueued || !s.IsWorkspaceNone() {
		t.Errorf("summary = %+v, want a listed queued record with no workspace", s)
	}
	if _, live, free, ok := c.Admit(context.Background(), 1); !ok || live != 0 || free != 1 {
		t.Errorf("Admit = live %d free %d ok %v, want 0, 1, true", live, free, ok)
	}
}

// Mutations that turn it red: write a fresh record in reserveFrom without
// looking for the queued one (two records), or let a queued record block in
// recordForRef (refusal).
func TestReserve_ReplacesAQueuedRecordForTheSameRef(t *testing.T) {
	c := New(capRunner(), WithSessionsDir(t.TempDir()), WithTmuxSession("forgectl"))
	ref := testRef(1)
	queued := seedOlderQueuedRecord(t, c, ref)

	path, err := c.Reserve(context.Background(), ref, 1, PrepareOpts{Agent: "claude"})
	if err != nil {
		t.Fatalf("Reserve over a queued record: %v", err)
	}
	if path != queued {
		t.Errorf("path = %q, want the queued record %q rewritten in place", path, queued)
	}
	if s := onlyRecord(t, c); s.Phase() != PhasePreparing || time.Since(s.CreatedAt()) > time.Hour {
		t.Errorf("summary = phase %q created %s, want preparing and created now", s.Phase(), s.CreatedAt())
	}
	if bc := readRecord(t, path); bc.Attempts != 0 || bc.LastError != "" || !bc.LastAttempt.IsZero() || bc.Revision != 4 {
		t.Errorf("record = %+v, want the old attempt fields cleared and revision 4", bc)
	}
}

func TestReserve_AtCapLeavesAQueuedRecordAlone(t *testing.T) {
	c := New(capRunner(), WithSessionsDir(t.TempDir()), WithTmuxSession("forgectl"))
	ref := testRef(1)
	seedPhaseRecord(t, c, testRef(2), PhasePreparing, "")
	queued := seedOlderQueuedRecord(t, c, ref)

	_, err := c.Reserve(context.Background(), ref, 1, PrepareOpts{Agent: "claude"})
	if _, _, ok := ReviewCapReached(err); !ok {
		t.Fatalf("Reserve = %v, want the cap refusal", err)
	}
	if bc := readRecord(t, queued); bc.Phase != PhaseQueued || bc.Revision != 3 {
		t.Errorf("record = phase %q revision %d, want it untouched", bc.Phase, bc.Revision)
	}
}

func TestPrepareMany_ReplacesAQueuedRecord(t *testing.T) {
	c := testClient(t, ghViewRunner())
	ref := testRef(42)
	seedOlderQueuedRecord(t, c, ref)

	results := c.PrepareMany(context.Background(), []Ref{ref}, 4, PrepareOpts{Agent: "claude"})
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("PrepareMany = %+v, want one prepared review", results)
	}
	if s := onlyRecord(t, c); s.Phase() != PhasePrepared {
		t.Errorf("phase = %q, want prepared", s.Phase())
	}
}

// The takeover of a queued record counts against the cap inside one batch.
//
// Mutation that turns it red: remove res.occupied++ in reserveQueuedRecord.
func TestPrepareMany_QueuedTakeoverCountsAgainstTheCap(t *testing.T) {
	c := testClient(t, ghViewRunner())
	first, second := testRef(1), testRef(2)
	seedOlderQueuedRecord(t, c, first)
	queued := seedOlderQueuedRecord(t, c, second)

	results := c.PrepareMany(context.Background(), []Ref{first, second}, 1, PrepareOpts{Agent: "claude"})
	if len(results) != 2 || results[0].Err != nil {
		t.Fatalf("PrepareMany = %+v, want the first review prepared", results)
	}
	if _, _, ok := ReviewCapReached(results[1].Err); !ok {
		t.Errorf("second result = %v, want the cap refusal", results[1].Err)
	}
	if bc := readRecord(t, queued); bc.Phase != PhaseQueued || bc.Revision != 3 {
		t.Errorf("record = phase %q revision %d, want it untouched", bc.Phase, bc.Revision)
	}
}

func TestTeardown_DiscardsAnOlderQueuedRecord(t *testing.T) {
	c := testClient(t, ghViewRunner())
	path := seedOlderQueuedRecord(t, c, testRef(1))

	if err := c.Teardown(context.Background(), path); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	summaries, unreadable, err := c.List(context.Background())
	if err != nil || unreadable != 0 || len(summaries) != 0 {
		t.Fatalf("List = %+v, %d, %v; want nothing left", summaries, unreadable, err)
	}
}
