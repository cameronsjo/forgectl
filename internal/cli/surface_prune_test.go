//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// pruneRepo is the repository the prune tests seed. A test that runs the real
// worktree check points it at a real one (realPruneRepo).
var pruneRepo = "/repo/p"

// realPruneRepo makes a git repository and seeds it for the rest of the test.
func realPruneRepo(t *testing.T) {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := (exec.OSRunner{}).Run(t.Context(), "git", "-C", repo, "init", "-q"); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	was := pruneRepo
	pruneRepo = repo
	t.Cleanup(func() { pruneRepo = was })
}

const (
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
		// The seeded worktrees are gone.
		worktreeHeld: func(context.Context, worker.LedgerID, string, string) (string, error) { return "", nil },
		session:      pruneSession,
		hc:           func() (pruneHc, error) { return nil, errHcNotOnPath },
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

// fakePruneHc answers prune's two hc reads and records what was asked.
type fakePruneHc struct {
	reason string
	err    error
	probe  backend.ProbeResult
	asked  []string
}

func (f *fakePruneHc) Abandoned(_ context.Context, _ backend.Ref, launched string, legacy bool) (string, error) {
	f.asked = append(f.asked, fmt.Sprintf("abandoned %s legacy=%v", launched, legacy))
	return f.reason, f.err
}

func (f *fakePruneHc) Probe(context.Context, backend.Ref) backend.ProbeResult {
	f.asked = append(f.asked, "probe")
	return f.probe
}

// legacyRefs is one encoded reference per host forgectl no longer supports.
func legacyRefs(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		t.Fatal(err)
	}
	server, err := backend.Fingerprint(backend.IncarnationInput{Endpoint: "/tmp/old.sock", Version: "1", Inode: 1})
	if err != nil {
		t.Fatal(err)
	}
	encode := func(ref backend.Ref, err error) json.RawMessage {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		data, err := ref.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	rex, err := backend.NewRexIdentity("session:01a1db33-daeb-7000-8000-000000000003", "block:01a1db33-daec-7000-8000-000000000005")
	if err != nil {
		t.Fatal(err)
	}
	cmux, err := backend.NewCMuxIdentity("3f2504e0-4f89-41d3-9a0c-0305e82c3301")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]json.RawMessage{
		"rex":   encode(backend.NewRexRef(backend.RexDefaultServer(), server, tag, rex)),
		"cmux":  encode(backend.NewCmuxRef(backend.CmuxDefaultServer(), server, tag, cmux)),
		"herdr": encode(testHerdrRef(t), nil),
	}
}

// TestRunPruneAsksHc: a closed row past the cutoff whose worktree is gone
// goes only when hc answers that its terminal is gone or finished. Any other
// answer, and no answer, keeps it and says why.
func TestRunPruneAsksHc(t *testing.T) {
	hcRow := launchedHcRow(t)
	stillThere := fmt.Errorf("%w: run surface close", hcadapter.ErrStillThere)
	down := backend.NewStartCause(backend.FailureUnavailable, errors.New("no core"))
	for name, tc := range map[string]struct {
		hc      fakePruneHc
		openErr error
		removed bool
		why     string
	}{
		"gone":             {hc: fakePruneHc{reason: "hc has no terminal at the worker's recorded address"}, removed: true, why: "hc has no terminal"},
		"finished":         {hc: fakePruneHc{err: stillThere, probe: backend.NewProbeFinished(0)}, removed: true, why: "terminal finished"},
		"finished, fault":  {hc: fakePruneHc{err: stillThere, probe: backend.NewProbeGone()}, removed: true, why: "terminal finished"},
		"live":             {hc: fakePruneHc{err: stillThere, probe: backend.NewProbePresent()}, why: "still running"},
		"another's":        {hc: fakePruneHc{err: stillThere, probe: backend.NewProbeIdentityMismatch(down)}, why: "is not this row's"},
		"probe unreadable": {hc: fakePruneHc{err: stillThere, probe: backend.NewProbeUnreadable(down)}, why: "hc did not answer"},
		"core unreadable":  {hc: fakePruneHc{err: fmt.Errorf("%w: hc server status: refused", hcadapter.ErrUnreadable)}, why: "hc server status: refused"},
		"another core":     {hc: fakePruneHc{err: fmt.Errorf("%w: pass --legacy-row", hcadapter.ErrSelectionUnproven)}, why: "a different hc core"},
		"hc not on PATH":   {openErr: errHcNotOnPath, why: "not found on PATH"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			seedClosedLedger(t, "old", pruneNow.Add(-pruneAge-time.Hour))
			if err := openPruneLedger(t).Update("old", func(r *worker.Row) { r.Ref, r.HcSelection = hcRow.Ref, hcRow.HcSelection }); err != nil {
				t.Fatal(err)
			}
			hc := tc.hc
			deps := testPruneDeps(t)
			deps.hc = func() (pruneHc, error) {
				if tc.openErr != nil {
					return nil, tc.openErr
				}
				return &hc, nil
			}
			// A preview decides the same and removes nothing.
			for _, dryRun := range []bool{true, false} {
				res, err := runPrune(t.Context(), deps, pruneNow, pruneAge, dryRun)
				if err != nil {
					t.Fatal(err)
				}
				items, wantLeft := res.Kept, "old"
				if tc.removed {
					items = res.Removed
					if !dryRun {
						wantLeft = ""
					}
				}
				if got := ledgerNames(t); got != wantLeft || len(items) != 1 || !strings.Contains(items[0].Reason, tc.why) {
					t.Fatalf("dry run %v: ledger left %q, result %+v; want %q left and a reason naming %q", dryRun, got, res, wantLeft, tc.why)
				}
				if strings.Contains(items[0].Reason, "--legacy-row") {
					t.Errorf("reason names a flag prune does not have: %q", items[0].Reason)
				}
			}
			if tc.openErr == nil && hc.asked[0] != "abandoned "+hcRow.HcSelection+" legacy=false" {
				t.Errorf("asked %q; want the row's recorded core selection and no legacy guess", hc.asked)
			}
			// The text output says why a closed row stayed.
			if !tc.removed {
				res, err := runPrune(t.Context(), deps, pruneNow, pruneAge, true)
				if err != nil {
					t.Fatal(err)
				}
				var out bytes.Buffer
				if err := reportPrune(&out, res, false); err != nil || !strings.Contains(out.String(), "kept old: ") || !strings.Contains(out.String(), tc.why) {
					t.Errorf("text %q, %v; want the kept row's reason", out.String(), err)
				}
			}
		})
	}
}

// TestRunPruneRowsHcIsNotAskedAbout: a row in a host forgectl no longer
// supports, or whose failed launch recorded no terminal, goes without hc, and
// hc is not even opened for it or for a row another rule keeps.
func TestRunPruneRowsHcIsNotAskedAbout(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	old := pruneNow.Add(-pruneAge - time.Hour)
	setRef := func(name string, fill func(*worker.Row)) {
		t.Helper()
		if err := openPruneLedger(t).Update(name, fill); err != nil {
			t.Fatal(err)
		}
	}
	for host, ref := range legacyRefs(t) {
		seedClosedLedger(t, host, old)
		setRef(host, func(r *worker.Row) { r.Ref = ref })
	}
	seedClosedLedger(t, "never-started", old)
	setRef("never-started", func(r *worker.Row) { r.Failure = "the launch failed" })
	seedClosedLedger(t, "unfinished", old)
	seedClosedLedger(t, "recovery", old)
	setRef("recovery", func(r *worker.Row) { r.Recovery = "0123456789abcdef" })
	seedClosedLedger(t, "bad-ref", old)
	setRef("bad-ref", func(r *worker.Row) { r.Ref = json.RawMessage(`{"ref":1}`) })
	hcRef := launchedHcRow(t).Ref
	seedClosedLedger(t, "young", pruneNow.Add(-time.Hour))
	setRef("young", func(r *worker.Row) { r.Ref = hcRef })
	seedPruneLedger(t, "running", func(r *worker.Row) { r.Stage, r.StartedAt, r.Ref = worker.StageLaunched, old, hcRef })
	seedClosedLedger(t, "worktree-there", old)
	setRef("worktree-there", func(r *worker.Row) { r.Ref = hcRef })

	deps := testPruneDeps(t)
	deps.worktreeHeld = func(_ context.Context, _ worker.LedgerID, _, path string) (string, error) {
		if path == "/wt/worktree-there" {
			return "still exists", nil
		}
		return "", nil
	}
	deps.hc = func() (pruneHc, error) {
		t.Error("hc was opened for rows that do not need it")
		return nil, errHcNotOnPath
	}
	res, err := runPrune(t.Context(), deps, pruneNow, pruneAge, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := itemNames(res.Removed), "ledger:cmux,ledger:herdr,ledger:never-started,ledger:rex"; got != want {
		t.Errorf("removed %s, want %s", got, want)
	}
	if got, want := ledgerNames(t), "bad-ref,recovery,running,unfinished,worktree-there,young"; got != want {
		t.Errorf("ledger left %s, want %s", got, want)
	}
	for _, it := range res.Removed {
		if it.Name != "never-started" && !strings.Contains(it.Reason, it.Name+", which forgectl no longer supports") {
			t.Errorf("%s removed for %q", it.Name, it.Reason)
		}
	}
}

// TestSurfacePruneAgainstAnHcProgram runs the whole command with an hc on
// PATH: one row's terminal is gone, one runs, one address was handed out
// again, and then hc stops answering.
func TestSurfacePruneAgainstAnHcProgram(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HC_SESSION", "")
	realPruneRepo(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	selection, err := hcadapter.Selection(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	server, err := backend.FingerprintHcCore("default", "core1")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-pruneAge - time.Hour)
	var liveLabel string
	for name, addr := range map[string]string{"gone": "t7", "live": "t8", "reused": "t9"} {
		tag, err := backend.NewRecoveryTag()
		if err != nil {
			t.Fatal(err)
		}
		id, err := backend.NewHcIdentity(addr, 1793409108596)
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
		if name == "live" {
			liveLabel = ref.OwnershipName()
		}
		seedClosedLedger(t, name, old)
		if err := openPruneLedger(t).Update(name, func(r *worker.Row) {
			r.Ref, r.HcSelection, r.Worktree = data, selection, worker.WorktreePath(pruneRepo, name)
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeHc := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\n"+body), 0o755); err != nil { //nolint:gosec // G306: the stand-in must be executable
			t.Fatal(err)
		}
	}
	run := func() string {
		t.Helper()
		var out, errOut bytes.Buffer
		cmd := newSurfacePruneCmd(module.Deps{Runner: exec.OSRunner{}})
		cmd.SetArgs([]string{"--json"})
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("prune: %v\n%s", err, errOut.String())
		}
		return out.String()
	}

	writeHc("echo 'core is down' >&2\nexit 1\n")
	if out := run(); ledgerNames(t) != "gone,live,reused" || strings.Count(out, "hc did not answer") != 3 {
		t.Fatalf("hc down: ledger %s\n%s", ledgerNames(t), out)
	}
	writeHc(`case "$*" in
"server status --json") echo '{"core":{"id":"core1"}}' ;;
*t7) echo '{"error":{"kind":"not_found","message":"no such terminal"}}' >&2; exit 1 ;;
*t8) echo '{"address":"t8","created_ms":1793409108596,"state":"live","labels":{"forgectl.surface":"` + liveLabel + `"}}' ;;
*t9) echo '{"address":"t9","created_ms":1793409999999,"state":"live","labels":{}}' ;;
*) echo "unexpected: $*" >&2; exit 9 ;;
esac
`)
	if out := run(); ledgerNames(t) != "live" {
		t.Fatalf("ledger left %s, want only live\n%s", ledgerNames(t), out)
	}
}

func TestWorktreeHeld_MemoizesListedWorktreesPerRepo(t *testing.T) {
	realPruneRepo(t)
	var listCalls int
	runner := &exec.FakeRunner{
		RunFunc: func(name string, args []string) (string, error) {
			if slices.Contains(args, "worktree") && slices.Contains(args, "list") {
				listCalls++
			}
			return (exec.OSRunner{}).Run(t.Context(), name, args...)
		},
	}
	held := worktreeHeld(runner, pruneSession)
	id := worker.LedgerID{Repo: pruneRepo, Session: pruneSession}
	for _, w := range []string{"w1", "w2", "w3", "w4"} {
		reason, err := held(t.Context(), id, w, worker.WorktreePath(pruneRepo, w))
		if err != nil || reason != "" {
			t.Fatalf("held(%s) = %q, %v; want empty, nil", w, reason, err)
		}
	}
	if listCalls != 1 {
		t.Fatalf("git worktree list ran %d time(s) for 4 workers in one repo, want 1", listCalls)
	}
}

// TestRunPruneClosedRowWithoutClosedAt pins, against real paths, that a
// closed ledger row from before closed_at existed goes only once its recorded
// worktree is gone.
func TestRunPruneClosedRowWithoutClosedAt(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	realPruneRepo(t)
	old := pruneNow.Add(-pruneAge - time.Hour)
	present, gone := t.TempDir(), filepath.Join(t.TempDir(), "removed")
	for name, wt := range map[string]string{"untimed-present": present, "untimed-gone": gone} {
		seedPruneLedger(t, name, func(r *worker.Row) {
			r.Stage, r.StartedAt, r.Worktree, r.Failure = worker.StageClosed, old, wt, "the launch failed"
		})
	}
	deps := testPruneDeps(t)
	deps.worktreeHeld = worktreeHeld(exec.OSRunner{}, pruneSession)
	res, err := runPrune(t.Context(), deps, pruneNow, pruneAge, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemNames(res.Removed); got != "ledger:untimed-gone" {
		t.Fatalf("removed %s", got)
	}
	if got := ledgerNames(t); got != "untimed-present" {
		t.Fatalf("ledger left %s", got)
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

// hookedLedger is a ledger whose Rows runs after once it has read, so a test
// can change the row between prune's read and its remove, or fail the read.
type hookedLedger struct {
	*worker.Ledger
	after func() error
}

func (l hookedLedger) Rows() ([]worker.Row, error) {
	rows, err := l.Ledger.Rows()
	if err != nil {
		return nil, err
	}
	if err := l.after(); err != nil {
		return nil, err
	}
	return rows, nil
}

// TestRunPruneKeepsARowThatChangedOrCouldNotBeRead: a worker relaunched under
// the same name while prune decided is not dropped, and a ledger whose rows
// cannot be read is noted and left alone.
func TestRunPruneKeepsARowThatChangedOrCouldNotBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		after func(t *testing.T) error
		want  string
	}{
		"changed": {after: func(t *testing.T) error {
			return openPruneLedger(t).Update("old", func(r *worker.Row) { r.StartedAt = pruneNow })
		}, want: "the row changed since prune read it"},
		"unreadable": {after: func(*testing.T) error { return errors.New("disk fault") }, want: "disk fault"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			seedClosedLedger(t, "old", pruneNow.Add(-pruneAge-time.Hour))
			if err := openPruneLedger(t).Update("old", func(r *worker.Row) { r.Failure = "the launch failed" }); err != nil {
				t.Fatal(err)
			}
			deps := testPruneDeps(t)
			deps.ledger = func(id worker.LedgerID) (pruneLedger, error) {
				led, err := worker.Open(id.Repo, id.Session)
				return hookedLedger{Ledger: led, after: func() error { return tc.after(t) }}, err
			}
			res, err := runPrune(t.Context(), deps, pruneNow, pruneAge, false)
			if err != nil {
				t.Fatal(err)
			}
			said := strings.Join(res.Notes, "\n")
			for _, it := range res.Kept {
				said += "\n" + it.Reason
			}
			if got := ledgerNames(t); got != "old" || len(res.Removed) != 0 || !strings.Contains(said, tc.want) {
				t.Fatalf("ledger left %q, result %+v; want the row kept and %q said", got, res, tc.want)
			}
		})
	}
}

// The suggested forget command names the row's repository, and its session
// when this environment opens another.
func TestForgetHint(t *testing.T) {
	id := worker.LedgerID{Repo: "/repo/p", Session: "hc:other"}
	for session, want := range map[string]string{
		"hc:other":   `forgectl surface forget w --repo "/repo/p" drops it by hand`,
		"hc:default": `HC_SESSION=other forgectl surface forget w --repo "/repo/p" drops it by hand (the row is in session hc:other)`,
	} {
		if got := forgetHint(id, "w", session); got != want {
			t.Errorf("session %s: %q, want %q", session, got, want)
		}
	}
	id.Session = "default"
	if got := forgetHint(id, "w", "hc:default"); !strings.Contains(got, "cannot open") {
		t.Errorf("a ledger forget cannot open: %q", got)
	}
}

// A close command for a row in another session carries HC_SESSION, and a
// ledger hc's verbs cannot open gets no command.
func TestSurfaceCommand(t *testing.T) {
	id := worker.LedgerID{Repo: "/repo/p", Session: "hc:other"}
	command, note, ok := surfaceCommand(id, "close", "w", "hc:default")
	if want := `HC_SESSION=other forgectl surface close w --repo "/repo/p"`; !ok || command != want || !strings.Contains(note, "hc:other") {
		t.Errorf("command %q, note %q, %v; want %q", command, note, ok, want)
	}
	id.Session = "default"
	if command, note, ok := surfaceCommand(id, "close", "w", "hc:default"); ok || command != "" || !strings.Contains(note, "cannot open") {
		t.Errorf("command %q, note %q, %v; want none", command, note, ok)
	}
}
