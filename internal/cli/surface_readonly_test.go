//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// readOnlySID is the session id readOnlySteps' build gives the worker.
const readOnlySID = "0a1b2c3d-0000-4000-8000-00000000abcd"

func readOnlySteps(t *testing.T) workerSteps {
	steps := goodSteps(t)
	steps.readOnlyDir = testRepoTop
	steps.addWorktree = func(context.Context) (worker.Worktree, error) {
		t.Error("a read-only launch created a worktree")
		return worker.Worktree{}, errors.New("no")
	}
	steps.build = func(cwd string) (launch.BuiltInvocation, error) {
		return launch.BuiltInvocation{Invocation: launch.Invocation{Harness: "claude", CWD: cwd}, Worker: true, ReadOnly: true, SessionID: readOnlySID}, nil
	}
	return steps
}

// TestReadOnlyLaunchRefusesABuildThatCanWrite is forgectl#1438's control at
// the launch: a worker with no worktree never starts from an invocation that
// was not built read-only, an ordinary worker build included.
func TestReadOnlyLaunchRefusesABuildThatCanWrite(t *testing.T) {
	led := testWorkerLedger(t)
	steps := readOnlySteps(t)
	steps.build = func(cwd string) (launch.BuiltInvocation, error) {
		return launch.BuiltInvocation{Invocation: launch.Invocation{Harness: "claude", CWD: cwd}, Worker: true}, nil
	}
	steps.launch = func(context.Context, launch.Invocation) (backend.Ref, error) {
		t.Error("a worker that can write was started with no worktree")
		return testHerdrRef(t), nil
	}
	if _, err := runWorkerSteps(t.Context(), led, "watch", "", steps); !errors.Is(err, errNotReadOnly) {
		t.Fatalf("err = %v, want errNotReadOnly", err)
	}
	if row := onlyRow(t, led); row.Stage != worker.StageFailed || !row.ReadOnly || !worker.CreatedNothing(row) {
		t.Errorf("row = %+v, want a failed read-only row that created nothing", row)
	}
}

func TestReadOnlyLaunchRunsInTheRepositoryRoot(t *testing.T) {
	led := testWorkerLedger(t)
	steps := readOnlySteps(t)
	var ran launch.Invocation
	steps.launch = func(_ context.Context, inv launch.Invocation) (backend.Ref, error) {
		ran = inv
		return testHerdrRef(t), nil
	}
	got, err := runWorkerSteps(t.Context(), led, "watch", "", steps)
	if err != nil {
		t.Fatalf("runWorkerSteps: %v", err)
	}
	if ran.CWD != testRepoTop || got.worktree != "" {
		t.Errorf("ran in %q with worktree %q, want %q and none", ran.CWD, got.worktree, testRepoTop)
	}
	row := onlyRow(t, led)
	if row.Stage != worker.StageLaunched || !row.ReadOnly || row.Worktree != "" || row.Branch != "" {
		t.Errorf("row = %+v", row)
	}
	// list must not report a worktree that happens to have the worker's name.
	path := worker.WorktreePath(testRepoTop, "watch")
	listed := reconcileRow(t.Context(), fakeProber{backend.NewProbePresent()}, row, testRepoTop, map[string]bool{path: true}, time.Unix(2e9, 0))
	if !listed.ReadOnly || listed.Worktree != "" || listed.WorktreePresent || listed.Orphan {
		t.Errorf("list row = %+v", listed)
	}
}

// readOnlyDeps is a claude launch config over a stub binary, in a folder-trust
// state that refuses nothing.
func readOnlyDeps(t *testing.T) module.Deps {
	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults = config.LaunchDefaults{Harness: "claude", BinaryPath: stubHarness(t)}
	return deps
}

// TestSurfaceReadOnlyLaunchLeavesTheRepoAlone drives the real command, first
// as a preview and then up to hc's create (which the stub refuses). The
// repository is byte for byte as it was, ignored files included, and hc was
// asked to start in its root.
func TestSurfaceReadOnlyLaunchLeavesTheRepoAlone(t *testing.T) {
	_, brief, hcLog, _ := handoffEnv(t, `case "$1" in
server) echo '{"core":{"id":"c1"}}'; exit 0;;
run) echo '{"error":{"kind":"invalid_params","message":"no"}}' >&2; exit 1;;
esac
exit 1
`)
	top := dryRunRepo(t)
	snapshot := func() string {
		return repoSnapshot(t, top) + "|" + gitIn(t, top, "status", "--porcelain", "--ignored") + "|" + gitIn(t, top, "rev-parse", "HEAD")
	}
	before := snapshot()
	deps := readOnlyDeps(t)
	args := []string{top, "--surface", "hc", "--read-only", "--name", "watch", "--brief", "@" + brief}

	out, _, err := runLaunchCmd(t, deps, append(args, "--dry-run", "--json")...)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var plan launchPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if w := plan.Worker; w == nil || !w.ReadOnly || w.Repo != top || w.Worktree != "" || w.Branch != "" || !w.Brief ||
		w.Posture["permission_mode"] != (postureSetting{Value: "default", Source: "read-only"}) {
		t.Errorf("preview = %s", out)
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the dry run called hc: %v", err)
	}

	if _, _, err := runLaunchCmd(t, deps, args...); err == nil {
		t.Fatal("a refused create reported success")
	}
	logged, err := os.ReadFile(hcLog) //nolint:gosec // G304: the test's own log
	if err != nil || !strings.Contains(string(logged), "--cwd "+top+" ") {
		t.Errorf("hc was not asked to start in %s (err %v):\n%s", top, err, logged)
	}
	if after := snapshot(); after != before {
		t.Errorf("the launch changed the repository:\nbefore %s\nafter  %s", before, after)
	}
}

func TestSurfaceReadOnlyRefusals(t *testing.T) {
	_, _, hcLog, state := handoffEnv(t, "exit 1\n")
	top := dryRunRepo(t)
	codexProfile := dryRunDeps(t)
	for name, c := range map[string]struct {
		deps module.Deps
		args []string
		want string
	}{
		"with a worktree": {readOnlyDeps(t), []string{"--surface", "hc", "--name", "w", "--worktree", "feat/x"}, "takes no --worktree"},
		"codex":           {readOnlyDeps(t), []string{"--surface", "hc", "--name", "w", "--harness", "codex"}, "claude only"},
		"pi":              {readOnlyDeps(t), []string{"--surface", "hc", "--name", "w", "--harness", "pi"}, "claude only"},
		"codex profile":   {codexProfile, []string{"--surface", "hc", "--name", "w"}, "claude only"},
		"no name":         {readOnlyDeps(t), []string{"--surface", "hc"}, "--name"},
		"tmux":            {readOnlyDeps(t), []string{"--surface", "tmux", "--name", "w"}, "--read-only needs --surface hc"},
		"no surface":      {readOnlyDeps(t), []string{"--name", "w"}, "--surface is required"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runLaunchCmd(t, c.deps, append([]string{top, "--read-only"}, c.args...)...)
			if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("exit %d (%v), want %d naming %q", ExitCode(err), err, exitUsage, c.want)
			}
		})
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refusal called hc: %v", err)
	}
	assertNoWorkerState(t, state, top)
}

// TestCloseReadOnlyNeverTouchesAWorktree: a worktree under the worker's name
// belongs to someone else, so close neither inspects nor removes it, and the
// preview says the same.
func TestCloseReadOnlyNeverTouchesAWorktree(t *testing.T) {
	for _, keep := range []bool{false, true} {
		row := launchedRow(t)
		row.Branch, row.ReadOnly = "", true
		f := fakeClose{result: backend.NewCloseClosed(), facts: cleanFacts}
		got := closeWorker(t.Context(), row, keep, time.Unix(1e9, 0), f.steps())
		if !got.Closed || got.Worktree != closeWorktreeNone || !got.Forgotten {
			t.Errorf("keep=%t: result %+v", keep, got)
		}
		if calls := strings.Join(f.calls, " "); calls != "close forget" {
			t.Errorf("keep=%t: calls %q, want close forget", keep, calls)
		}
		plan := planClose(t.Context(), row, keep, time.Unix(1e9, 0), f.steps().inspect)
		if plan.Worktree != closeWorktreeNone || !plan.WouldForget || len(f.calls) != 2 {
			t.Errorf("keep=%t: plan %+v, calls %q", keep, plan, f.calls)
		}
	}
}

func TestStatusRefusesAReadOnlyWorker(t *testing.T) {
	_, _, _, _ = handoffEnv(t, "exit 1\n")
	top := dryRunRepo(t)
	led, err := worker.Open(top, "hc:default")
	if err != nil {
		t.Fatal(err)
	}
	if err := led.Begin(worker.Row{Name: "watch", ReadOnly: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	cmd := newSurfaceStatusCmd(readOnlyDeps(t))
	cmd.SetArgs([]string{"watch", "--repo", top})
	if err := cmd.ExecuteContext(t.Context()); ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("exit %d (%v)", ExitCode(err), err)
	}
	if _, err := os.Stat(filepath.Join(top, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status created .claude: %v", err)
	}
}

// TestReadOnlyBriefCarriesItsOwnRules: no shell or commit rules for a worker
// that has neither, and no provenance trailers.
func TestReadOnlyBriefCarriesItsOwnRules(t *testing.T) {
	prompt, brief, err := composeLaunchBrief("Watch issue 7.", true, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{worker.LaunchPreamble, "Watch issue 7.", worker.MarkerRule, worker.ApproveMergeRule, worker.ReadOnlyRule, brief.Marker} {
		if !strings.Contains(prompt, want) {
			t.Errorf("brief lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, worker.CommandRules) {
		t.Errorf("a worker with no shell got the command rules:\n%s", prompt)
	}
	if err := worker.CheckBrief(prompt, worker.ViaLaunch); err != nil {
		t.Errorf("the composed brief fails its own check: %v", err)
	}
}

// TestReadOnlyBriefFollowUp: a later surface brief asks a read-only worker for
// what it found, not for the branch, commit and PR it cannot make.
func TestReadOnlyBriefFollowUp(t *testing.T) {
	line := briefComposer(true)("Look again.", testBriefMarker)
	if !strings.Contains(line, "Look again. ") || !strings.Contains(line, testBriefMarker+", a colon") || !strings.Contains(line, "what you found") {
		t.Errorf("follow-up brief = %q", line)
	}
	if strings.Contains(line, "branch") || strings.Contains(line, "\n") {
		t.Errorf("follow-up brief asks for a branch or is not one line: %q", line)
	}
	if ordinary := briefComposer(false)("Look again.", testBriefMarker); !strings.Contains(ordinary, "(branch, commit, PR)") || len(line) > len(ordinary) {
		t.Errorf("the read-only line (%d bytes) must fit the cap measured with the ordinary one: %q", len(line), ordinary)
	}
}

// TestHcBriefUsesTheRowsReportWording: the brief sent takes its report wording
// from the worker's own ledger row.
func TestHcBriefUsesTheRowsReportWording(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		led := testWorkerLedger(t)
		opened := launchedLedgerRow(t, led, time.Unix(1e9, 0))
		if err := led.Update(opened.Name, func(r *worker.Row) { r.ReadOnly = readOnly }); err != nil {
			t.Fatal(err)
		}
		f := hcBriefFake{statuses: []hcadapter.Worker{{Live: true, Status: "idle", Turn: 3}}, sendRes: hcadapter.SendResult{Status: "working", Turn: 4}}
		res := hcBriefLocked(t.Context(), led.LockBrief, opened, f.steps(), "Look again.", testBriefMarker)
		if res.Outcome != briefSent || len(f.sent) != 1 {
			t.Fatalf("readOnly=%t: result %+v, sent %q", readOnly, res, f.sent)
		}
		if got := strings.Contains(f.sent[0], "(branch, commit, PR)"); got == readOnly {
			t.Errorf("readOnly=%t: sent %q", readOnly, f.sent[0])
		}
	}
}

// launchReadOnly runs a read-only launch to its end and returns the ledger.
func launchReadOnly(t *testing.T) *worker.Ledger {
	t.Helper()
	led := testWorkerLedger(t)
	if _, err := runWorkerSteps(t.Context(), led, "watch", "", readOnlySteps(t)); err != nil {
		t.Fatalf("runWorkerSteps: %v", err)
	}
	return led
}

// TestResumeRefusesAReadOnlyWorker: a resume, a fork and a dry run of a
// read-only worker's session are refused, while its row exists and after close
// has removed it. An ordinary session still resumes.
func TestResumeRefusesAReadOnlyWorker(t *testing.T) {
	led := launchReadOnly(t)
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	installUsageProbe(t)
	attempt := func(id string, live bool, flags resumeFlags) error {
		cmd, _, _ := newTestCmd()
		return resumeSessionWith(cmd, usageResumeConfig(false), nil, resume.Session{ID: id, Cwd: t.TempDir(), Live: live, Pid: 42}, flags)
	}
	refused := func(when string) {
		t.Helper()
		for name, flags := range map[string]resumeFlags{
			"resume": {}, "fork": {fork: true}, "dry run": {dryRun: true}, "restart's relaunch": {keepMode: true},
		} {
			for _, live := range []bool{false, true} {
				if err := attempt(readOnlySID, live, flags); ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "read-only worker") {
					t.Errorf("%s, %s, live=%t: exit %d (%v), want a read-only refusal", when, name, live, ExitCode(err), err)
				}
			}
		}
	}
	refused("open")

	row := onlyRow(t, led)
	f := fakeClose{result: backend.NewCloseClosed()}
	steps := f.steps()
	steps.forget = func() error { return led.RemoveIf(row.Name, worker.SameRow(row)) }
	if got := closeWorker(t.Context(), row, false, time.Unix(1e9, 0), steps); !got.Forgotten {
		t.Fatalf("close = %+v", got)
	}
	if rows, err := led.Rows(); err != nil || len(rows) != 0 {
		t.Fatalf("rows after close = %+v, %v", rows, err)
	}
	refused("closed")

	if err := attempt("0a1b2c3d-0000-4000-8000-00000000ffff", false, resumeFlags{}); err != nil {
		t.Errorf("an ordinary session was refused: %v", err)
	}
}

// TestResumeRefusesWhenTheRecordCannotBeRead: an unreadable record is not
// taken as "not read-only".
func TestResumeRefusesWhenTheRecordCannotBeRead(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if err := os.Mkdir(filepath.Join(state, "forgectl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(state, "forgectl", "surface")); err != nil {
		t.Fatal(err)
	}
	if err := refuseReadOnlySession(readOnlySID); ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "cannot tell") {
		t.Fatalf("exit %d (%v), want a refusal", ExitCode(err), err)
	}
}

// TestReadOnlyLaunchNeedsItsSessionRecorded: with no record a resume could not
// be refused, so the worker does not start.
func TestReadOnlyLaunchNeedsItsSessionRecorded(t *testing.T) {
	led := testWorkerLedger(t)
	steps := readOnlySteps(t)
	steps.build = func(cwd string) (launch.BuiltInvocation, error) {
		return launch.BuiltInvocation{Invocation: launch.Invocation{Harness: "claude", CWD: cwd}, Worker: true, ReadOnly: true}, nil
	}
	steps.launch = func(context.Context, launch.Invocation) (backend.Ref, error) {
		t.Error("a read-only worker started with no session record")
		return testHerdrRef(t), nil
	}
	if _, err := runWorkerSteps(t.Context(), led, "watch", "", steps); !errors.Is(err, worker.ErrBadSessionID) {
		t.Fatalf("err = %v, want ErrBadSessionID", err)
	}
}

// TestResumeRestartLeavesAReadOnlyWorkerRunning: restart would stop the worker
// and then have its relaunch refused, so it never signals one, with or without
// a pane, and suggests no by-hand resume.
func TestResumeRestartLeavesAReadOnlyWorkerRunning(t *testing.T) {
	for name, c := range map[string]struct {
		noPane bool
		err    error
		want   string
	}{
		"in a pane":  {want: "read-only worker"},
		"no pane":    {noPane: true, want: "read-only worker"},
		"unreadable": {err: errors.New("disk"), want: "cannot tell whether"},
	} {
		t.Run(name, func(t *testing.T) {
			env := &cliRestartEnv{}
			restartFixture(t, env)
			if c.noPane {
				env.pane = ""
			}
			stub := restartOverride
			restartOverride = func(r *resume.RestartRequest) {
				stub(r)
				r.ReadOnly = func(id string) (bool, error) { return id == restartSID && c.err == nil, c.err }
			}
			out, err := runRestartCmd(t, "--outdated")
			if err != nil || !strings.Contains(out, c.want) || strings.Contains(out, "forgectl resume") {
				t.Errorf("err %v, output:\n%s", err, out)
			}
			if env.terminated != 0 || env.relaunched != 0 {
				t.Errorf("terminated %d, relaunched %d, want 0 and 0", env.terminated, env.relaunched)
			}
		})
	}
}
