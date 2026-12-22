//go:build unix

package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

const (
	pruneRepo = "/repo/p"
	// pruneSession is the ledger session the prune tests seed.
	pruneSession = "hc:default"
	pruneAge     = 30 * 24 * time.Hour
)

var pruneNow = time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)

// testPruneDeps is prune over the real ledgers and status cache under the
// test's XDG_STATE_HOME.
func testPruneDeps(t *testing.T) pruneDeps {
	t.Helper()
	return pruneDeps{
		ledgers: worker.ListLedgers,
		ledger:  func(id worker.LedgerID) (pruneLedger, error) { return worker.Open(id.Repo, id.Session) },
		cache:   mustStatusCache(t),
		// The seeded worktree paths do not exist.
		worktreeGone: func(string) (bool, error) { return true, nil },
	}
}

func mustStatusCache(t *testing.T) worker.StatusCache {
	t.Helper()
	c, err := worker.OpenStatusCache()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func openPruneLedger(t *testing.T) *worker.Ledger {
	t.Helper()
	led, err := worker.Open(pruneRepo, pruneSession)
	if err != nil {
		t.Fatal(err)
	}
	return led
}

// seedPruneLedger writes a ledger row in pruneRepo and applies fill to it.
func seedPruneLedger(t *testing.T, name string, fill func(*worker.Row)) {
	t.Helper()
	led := openPruneLedger(t)
	if err := led.Begin(worker.Row{Name: name, Branch: "worker/" + name}); err != nil {
		t.Fatal(err)
	}
	if err := led.Update(name, fill); err != nil {
		t.Fatal(err)
	}
}

// seedClosedLedger writes a closed ledger row in pruneRepo, started a day
// before it was closed.
func seedClosedLedger(t *testing.T, name string, closed time.Time) {
	t.Helper()
	seedPruneLedger(t, name, func(r *worker.Row) {
		r.Stage, r.StartedAt, r.ClosedAt, r.Worktree = worker.StageClosed, closed.Add(-24*time.Hour), &closed, "/wt/"+name
	})
}

func ledgerNames(t *testing.T) string {
	t.Helper()
	rows, err := openPruneLedger(t).Rows()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func itemNames(items []worker.PruneItem) string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Kind+":"+it.Name)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func TestRunPruneHerdrUnreadable(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	seedClosedLedger(t, "old", pruneNow.Add(-pruneAge-time.Hour))
	res, err := runPrune(t.Context(), testPruneDeps(t), pruneNow, pruneAge, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := ledgerNames(t); got != "old" || len(res.Removed) != 0 {
		t.Fatalf("ledger left %s, removed %s; herdr unreadable must remove no ledger row", got, itemNames(res.Removed))
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "herdr could not be read") }) {
		t.Fatalf("notes %q do not say herdr was unreadable", res.Notes)
	}
}

func TestSurfacePruneUsageErrors(t *testing.T) {
	for _, arg := range []string{"30m", "0d", "soon"} {
		cmd := newSurfacePruneCmd(module.Deps{})
		cmd.SetArgs([]string{"--older-than", arg})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		err := cmd.Execute()
		var coded interface{ ExitCode() int }
		if !errors.As(err, &coded) || coded.ExitCode() != exitUsage {
			t.Fatalf("--older-than %s: %v; want exit %d", arg, err, exitUsage)
		}
	}
}

// TestSurfacePruneStateUnreadableExitsOne pins ADR-0015's split: state
// prune cannot open is exit 1 (failed), and 2 stays for usage errors.
func TestSurfacePruneStateUnreadableExitsOne(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "relative/state")
	cmd := newSurfacePruneCmd(module.Deps{})
	cmd.SetArgs([]string{"--dry-run"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	if err == nil || ExitCode(err) != exitFailed {
		t.Fatalf("%v: exit %d, want %d", err, ExitCode(err), exitFailed)
	}
}

// seedStatusCache writes a cache entry as an older build left it, last
// written at.
func seedStatusCache(t *testing.T, head string, at time.Time) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "forgectl", "surface")
	if err := os.MkdirAll(dir, 0o700); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
		t.Fatal(err)
	}
	path := filepath.Join(dir, "status-cache-"+head+".json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
		t.Fatal(err)
	}
}

// Old status cache entries go and young ones stay; --dry-run removes
// neither. The queue files an older build left are never touched.
func TestRunPruneStatusCache(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	oldHead, newHead := strings.Repeat("a", 40), strings.Repeat("b", 40)
	seedStatusCache(t, oldHead, pruneNow.Add(-pruneAge-time.Hour))
	seedStatusCache(t, newHead, pruneNow.Add(-time.Hour))
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "forgectl", "surface")
	leftovers := []string{"queue.json", "drain.json", "drain-events.jsonl", "usage-daily.jsonl", "merge-audit.jsonl"}
	for _, name := range leftovers {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
			t.Fatal(err)
		}
		at := pruneNow.Add(-2 * pruneAge)
		if err := os.Chtimes(path, at, at); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
			t.Fatal(err)
		}
	}
	for _, dryRun := range []bool{true, false} {
		res, err := runPrune(t.Context(), testPruneDeps(t), pruneNow, pruneAge, dryRun)
		if err != nil {
			t.Fatal(err)
		}
		if got := itemNames(res.Removed); got != "status-cache:"+oldHead || res.DryRun != dryRun {
			t.Fatalf("dry run %v: removed %s", dryRun, got)
		}
		entries, err := mustStatusCache(t).Entries()
		want := 1
		if dryRun {
			want = 2
		}
		if err != nil || len(entries) != want {
			t.Fatalf("dry run %v: left %+v, %v; want %d", dryRun, entries, err, want)
		}
	}
	for _, name := range leftovers {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
			t.Errorf("%s: %v; prune must leave the old queue files alone", name, err)
		}
	}
}

// A ledger file prune cannot read is named in the notes and stops nothing
// else.
func TestRunPruneNotesAnUnreadableLedgerFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	oldHead := strings.Repeat("a", 40)
	seedStatusCache(t, oldHead, pruneNow.Add(-pruneAge-time.Hour))
	const badName = "0123456789abcdef0123456789abcdef.json"
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "forgectl", "surface", badName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil { //nolint:gosec // G703: the test's own t.TempDir state directory
		t.Fatal(err)
	}
	res, err := runPrune(t.Context(), testPruneDeps(t), pruneNow, pruneAge, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemNames(res.Removed); got != "status-cache:"+oldHead {
		t.Fatalf("removed %s", got)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, badName) }) {
		t.Fatalf("notes %q do not name %s", res.Notes, badName)
	}
}
