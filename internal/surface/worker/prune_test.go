package worker

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const pruneAge = 30 * 24 * time.Hour

var (
	pruneT0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	pruneID = LedgerID{Repo: "/r", Session: "s1"}
)

func ledgerRow(name, launchID string, stage Stage, started time.Time, ref bool) Row {
	r := Row{Name: name, LaunchID: launchID, Stage: stage, StartedAt: started}
	if ref {
		r.Ref = json.RawMessage(`{"ref":1}`)
	}
	return r
}

func closedRow(r Row, at time.Time) Row {
	r.ClosedAt = &at
	return r
}

// terminalGone answers that every row's terminal is gone.
func terminalGone(LedgerID, Row) (bool, string) { return true, "terminal gone" }

func pruneNames(items []PruneItem) string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Kind+":"+it.Name)
	}
	return strings.Join(out, ",")
}

func pruneReason(t *testing.T, items []PruneItem, kind, name string) string {
	t.Helper()
	for _, it := range items {
		if it.Kind == kind && it.Name == name {
			return it.Reason
		}
	}
	t.Fatalf("no %s item %s in %s", kind, name, pruneNames(items))
	return ""
}

// TestPlanPruneClosedLedgerRows pins how closed ledger rows age: by
// closed_at when they have one (a row started long ago but closed
// yesterday stays). A row goes only once its worktree is proven gone, at the
// recorded path or, with none, at the path forgectl uses for its name.
func TestPlanPruneClosedLedgerRows(t *testing.T) {
	now := pruneT0.Add(60 * 24 * time.Hour)
	old := now.Add(-pruneAge - time.Hour)
	young := now.Add(-pruneAge + time.Hour)
	withWT := func(r Row, path string) Row { r.Worktree = path; return r }
	asked := map[string]bool{}
	in := PruneInput{Now: now, OlderThan: pruneAge, TerminalGone: terminalGone,
		Ledgers: []PruneLedger{{ID: pruneID, Rows: []Row{
			withWT(closedRow(ledgerRow("closed-yesterday", "", StageClosed, old, false), young), "/wt/a"),
			withWT(closedRow(ledgerRow("closed-long-ago", "", StageClosed, old, false), old), "/wt/b"),
			withWT(closedRow(ledgerRow("closed-long-ago-kept", "", StageClosed, old, false), old), "/wt/present"),
			withWT(ledgerRow("untimed-gone", "", StageClosed, old, false), "/wt/gone"),
			withWT(ledgerRow("untimed-present", "", StageClosed, old, false), "/wt/present"),
			withWT(ledgerRow("untimed-unknown", "", StageClosed, old, false), "/wt/unknown"),
			ledgerRow("untimed-no-path", "", StageClosed, old, false),
			ledgerRow("untimed-no-path-there", "", StageClosed, old, false),
			closedRow(ledgerRow("no-path-there", "", StageClosed, old, false), old),
			withWT(ledgerRow("untimed-young", "", StageClosed, young, false), "/wt/gone-young"),
		}}},
		WorktreeHeld: func(id LedgerID, _, path string) (string, error) {
			asked[path] = true
			switch path {
			case "/wt/present", WorktreePath(id.Repo, "no-path-there"), WorktreePath(id.Repo, "untimed-no-path-there"):
				return "still exists", nil
			case "/wt/unknown":
				return "", errors.New("permission denied")
			}
			return "", nil
		},
	}
	p := PlanPrune(in)
	if got, want := pruneNames(p.Remove), "ledger:closed-long-ago,ledger:untimed-gone,ledger:untimed-no-path"; got != want {
		t.Fatalf("remove %s, want %s", got, want)
	}
	for name, want := range map[string]string{
		"closed-yesterday":      "not older than the cutoff",
		"untimed-present":       "still exists",
		"closed-long-ago-kept":  "kept worktree /wt/present still exists",
		"untimed-unknown":       "cannot be checked: permission denied",
		"untimed-young":         "has no closed_at, not older than the cutoff",
		"no-path-there":         "(no path was recorded) still exists",
		"untimed-no-path-there": "(no path was recorded) still exists",
	} {
		if got := pruneReason(t, p.Keep, PruneKindLedger, name); !strings.Contains(got, want) {
			t.Errorf("%s kept for %q, want %q", name, got, want)
		}
	}
	if asked["/wt/a"] || asked["/wt/gone-young"] {
		t.Fatalf("the worktree was checked for a row inside the cutoff: %v", asked)
	}
	if !asked["/wt/b"] {
		t.Fatal("an old closed row's worktree was not checked before removing it")
	}
}

// Only closed rows go: an old row at any other stage stays, and names its
// stage.
func TestPlanPruneKeepsRowsNotClosed(t *testing.T) {
	now := pruneT0.Add(60 * 24 * time.Hour)
	old := now.Add(-pruneAge - time.Hour)
	p := PlanPrune(PruneInput{Now: now, OlderThan: pruneAge, Ledgers: []PruneLedger{{ID: pruneID, Rows: []Row{
		ledgerRow("running", "", StageLaunched, old, true),
		ledgerRow("failed", "", StageFailed, old, true),
	}}}})
	if len(p.Remove) != 0 {
		t.Fatalf("remove %s", pruneNames(p.Remove))
	}
	for name, want := range map[string]string{"running": "stage launched", "failed": "stage failed"} {
		if got := pruneReason(t, p.Keep, PruneKindLedger, name); !strings.Contains(got, want) {
			t.Errorf("%s kept for %q, want %q", name, got, want)
		}
	}
}

// A ledger row or cache entry exactly at the cutoff stays; one second past
// it goes, and the item carries the row or entry the caller removes.
func TestPlanPruneLedgerAndCacheCutoffBoundary(t *testing.T) {
	now := pruneT0.Add(60 * 24 * time.Hour)
	at := now.Add(-pruneAge)
	p := PlanPrune(PruneInput{Now: now, OlderThan: pruneAge, TerminalGone: terminalGone,
		WorktreeHeld: func(LedgerID, string, string) (string, error) { return "", nil },
		Ledgers: []PruneLedger{{ID: pruneID, Rows: []Row{
			closedRow(ledgerRow("at", "", StageClosed, at, false), at),
			closedRow(ledgerRow("past", "", StageClosed, at, false), at.Add(-time.Second)),
		}}},
		Cache: []StatusCacheEntry{{Head: "head-at", ModTime: at}, {Head: "head-past", ModTime: at.Add(-time.Second)}},
	})
	if got := pruneNames(p.Remove); got != "ledger:past,status-cache:head-past" {
		t.Fatalf("remove %s", got)
	}
	if id, row := p.Remove[0].LedgerRow(); id != pruneID || row.Name != "past" {
		t.Fatalf("ledger item names %v %q", id, row.Name)
	}
	if e := p.Remove[1].CacheEntry(); e.Head != "head-past" {
		t.Fatalf("cache item names %q", e.Head)
	}
}

// The terminal is asked about last, and only for a row everything else would
// remove; a row it does not clear stays with its reason. With no way to ask,
// no ledger row goes. Cache entries do not depend on it.
func TestPlanPruneAsksAboutTheTerminal(t *testing.T) {
	now := pruneT0.Add(60 * 24 * time.Hour)
	old, young := now.Add(-pruneAge-time.Hour), now.Add(-time.Hour)
	withWT := func(r Row, path string) Row { r.Worktree = path; return r }
	var asked []string
	in := PruneInput{Now: now, OlderThan: pruneAge,
		Ledgers: []PruneLedger{{ID: pruneID, Rows: []Row{
			closedRow(ledgerRow("gone", "", StageClosed, old, true), old),
			closedRow(ledgerRow("live", "", StageClosed, old, true), old),
			withWT(ledgerRow("untimed", "", StageClosed, old, true), "/wt/gone"),
			closedRow(ledgerRow("young", "", StageClosed, old, true), young),
			ledgerRow("running", "", StageLaunched, old, true),
			withWT(closedRow(ledgerRow("kept-worktree", "", StageClosed, old, true), old), "/wt/present"),
		}}},
		Cache: []StatusCacheEntry{{Head: "h", ModTime: old}},
		WorktreeHeld: func(_ LedgerID, _, path string) (string, error) {
			if path == "/wt/present" {
				return "still exists", nil
			}
			return "", nil
		},
		TerminalGone: func(_ LedgerID, r Row) (bool, string) {
			asked = append(asked, r.Name)
			if r.Name == "live" {
				return false, "still live"
			}
			return true, "terminal gone"
		},
	}
	p := PlanPrune(in)
	if got := pruneNames(p.Remove); got != "ledger:gone,ledger:untimed,status-cache:h" {
		t.Fatalf("remove %s", got)
	}
	if got := pruneReason(t, p.Remove, PruneKindLedger, "gone"); !strings.HasSuffix(got, "; terminal gone") {
		t.Errorf("gone removed for %q; want the terminal's reason too", got)
	}
	if got := pruneReason(t, p.Keep, PruneKindLedger, "live"); got != "still live" {
		t.Errorf("live kept for %q", got)
	}
	if got := strings.Join(asked, ","); got != "gone,live,untimed" {
		t.Errorf("asked about %s; want only the rows everything else would remove", got)
	}

	in.TerminalGone = nil
	p = PlanPrune(in)
	if got := pruneNames(p.Remove); got != "status-cache:h" {
		t.Fatalf("with no way to ask: remove %s", got)
	}
	if got := pruneReason(t, p.Keep, PruneKindLedger, "gone"); !strings.Contains(got, "terminal cannot be checked") {
		t.Errorf("gone kept for %q", got)
	}
}

// A ledger that could not be read is noted by repo and cause.
func TestPlanPruneNotesAnUnreadableLedger(t *testing.T) {
	p := PlanPrune(PruneInput{Now: pruneT0, OlderThan: pruneAge, Ledgers: []PruneLedger{{ID: pruneID, Err: "hardlinked"}}})
	if len(p.Remove)+len(p.Keep) != 0 || !slices.ContainsFunc(p.Notes, func(n string) bool {
		return strings.Contains(n, pruneID.Repo) && strings.Contains(n, "hardlinked")
	}) {
		t.Fatalf("%+v", p)
	}
}

// A read-only row never had a worktree, so one under its name, which belongs
// to someone else, does not keep the row and is not looked at.
func TestPlanPruneSkipsTheWorktreeOfAReadOnlyRow(t *testing.T) {
	now := pruneT0.Add(60 * 24 * time.Hour)
	old := now.Add(-pruneAge - time.Hour)
	row := closedRow(ledgerRow("watch", "", StageClosed, old, false), old)
	row.ReadOnly = true
	p := PlanPrune(PruneInput{Now: now, OlderThan: pruneAge, TerminalGone: terminalGone,
		Ledgers: []PruneLedger{{ID: pruneID, Rows: []Row{row}}},
		WorktreeHeld: func(LedgerID, string, string) (string, error) {
			t.Error("the worktree under a read-only worker's name was checked")
			return "still exists", nil
		},
	})
	if got := pruneNames(p.Remove); got != "ledger:watch" {
		t.Fatalf("remove %q, keep %q", got, pruneNames(p.Keep))
	}
}
