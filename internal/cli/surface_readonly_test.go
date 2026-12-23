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
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

func readOnlySteps(t *testing.T) workerSteps {
	steps := goodSteps(t)
	steps.readOnlyDir = testRepoTop
	steps.addWorktree = func(context.Context) (worker.Worktree, error) {
		t.Error("a read-only launch created a worktree")
		return worker.Worktree{}, errors.New("no")
	}
	steps.build = func(cwd string) (launch.BuiltInvocation, error) {
		return launch.BuiltInvocation{Invocation: launch.Invocation{Harness: "claude", CWD: cwd}, Worker: true, ReadOnly: true}, nil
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
