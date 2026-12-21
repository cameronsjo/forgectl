package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/sandbox"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Recorder is notified as each step completes so a run can be checkpointed for
// `--resume`. A nil Recorder (the default) disables checkpointing — plain
// `workflow run` without resume behaves exactly as before. It is handed the
// PLAN-TIME step (params resolved, prior-step exports still the literal ${name})
// so the input hash it records is stable across runs.
type Recorder interface {
	Record(index int, s PlanStep) error
}

// Executor runs a Plan's steps in order through one constructor-injected
// exec.Runner (mirrors tmux.New / projects.New), threading a shared Context
// so steps compose on each other's exports.
type Executor struct {
	run        exec.Runner
	registry   StepRegistry
	dryRun     bool
	recorder   Recorder
	resumeFrom int
	progress   func(i, n int, uses string)
}

// Option configures an Executor at construction.
type Option func(*Executor)

// WithDryRun sets dry-run mode: Run returns without invoking any StepRunner,
// so zero Runner calls are issued.
func WithDryRun(dryRun bool) Option {
	return func(e *Executor) { e.dryRun = dryRun }
}

// WithRecorder attaches a Recorder that is called after each step succeeds, so
// a crash mid-workflow leaves a resumable checkpoint on disk.
func WithRecorder(r Recorder) Option {
	return func(e *Executor) { e.recorder = r }
}

// WithProgress sets a callback invoked before each step that will execute (a
// step skipped by WithResumeFrom does not call it). i is the 1-based position
// in the plan and n is the plan's full length, so a resumed run reports 3/5,
// not 1/3. The callback must not block; the workflow package stays ignorant of
// what it feeds.
func WithProgress(fn func(i, n int, uses string)) Option {
	return func(e *Executor) { e.progress = fn }
}

// WithResumeFrom skips the first `from` steps: their checkpoints were validated
// by the caller (matching definition hash and per-step input hash), so they are
// treated as already complete and not re-executed. Steps at or after `from` run
// normally. Zero (the default) executes the whole plan.
func WithResumeFrom(from int) Option {
	return func(e *Executor) { e.resumeFrom = from }
}

// NewExecutor builds an Executor over the given Runner and step registry.
// The registry is the MERGED vocabulary from NewRegistry — the same one
// BuildPlan reads exports from, so plan-time deferral and run-time dispatch
// can never drift (ADR-0005).
func NewExecutor(run exec.Runner, registry StepRegistry, opts ...Option) *Executor {
	e := &Executor{run: run, registry: registry}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// builtinRegistry returns the engine-owned step vocabulary: the generic
// escape hatch (run), the sandbox-backed verbs (worktree/clone/teardown),
// and the collect stub (spike scope). strip belongs to the quarantine module
// and launch to the launch module — contributed through NewRegistry, not
// listed here (ADR-0005's verb redistribution).
//
// GuardedFields (step.Def) is declared here, at the one place each verb is
// defined, so the bless-time injection guard's model of danger can never drift
// from the runner that actually executes the verb. `run` is the arbitrary-exec
// escape hatch: its cmd and args choose what runs, so both are guarded.
// worktree/clone take repo/ref, which merely NAME data — parameterizing them
// (`--param repo=owner/x`) is the feature, and the sandbox contains what they
// fetch. teardown's Workspace is an implicit Context input rather than a TOML
// field; guarding it makes blessing prove that ${workspace} came from an
// earlier worktree/clone step. collect's `from`
// merely names a data path to read, but `to` is a write DESTINATION: a ${param}
// there would let an agent redirect where the human-blessed bytes land at run
// time, so `to` is a guarded write sink. The guard is bless-time, so closing it
// now — while collect is still an unwired stub — costs nothing and means the
// sink is sealed before the runner that honors `to` ever ships.
func builtinRegistry() StepRegistry {
	return StepRegistry{
		"run":      {Runner: runStep, GuardedFields: []string{"Cmd", "Args"}},
		"worktree": {Runner: newSandboxStep(false), Exports: []string{"workspace"}},
		"clone":    {Runner: newSandboxStep(true), Exports: []string{"workspace"}},
		"teardown": {Runner: teardownStep, GuardedFields: []string{"Workspace"}},
		"collect":  {Runner: notYetWiredStep, GuardedFields: []string{"To"}},
	}
}

// NewRegistry merges the engine built-ins with module step contributions
// into the one registry BuildPlan AND NewExecutor consume. Any collision —
// a module shadowing a builtin, or two modules claiming the same verb — is
// an error, never a silent last-wins (each contribution is passed
// separately so cross-module collisions are visible here).
func NewRegistry(contributions ...StepRegistry) (StepRegistry, error) {
	merged := builtinRegistry()
	for _, contributed := range contributions {
		for name, def := range contributed {
			if _, exists := merged[name]; exists {
				return nil, fmt.Errorf("step verb %q registered twice (module collides with a builtin or another module)", name)
			}
			merged[name] = def
		}
	}
	return merged, nil
}

// Run executes plan's steps in order. In dry-run mode it returns immediately
// after receiving plan — no StepRunner is invoked, so the caller (or a test
// asserting on a FakeRunner) sees zero Runner calls.
func (e *Executor) Run(ctx context.Context, plan Plan, wctx *Context) error {
	slog.Debug("Preparing to execute workflow plan.", "workflowName", plan.Name, "stepCount", len(plan.Steps))
	if e.dryRun {
		slog.Debug("Dry-run mode: skipping execution")
		return nil
	}
	// Seed every resolved param, defaults included, so a step template can be
	// resolved in one pass against params plus exports. Params and exports
	// share one namespace and BuildPlan refuses a collision, so no export is
	// shadowed.
	for name, v := range plan.params {
		wctx.Set(name, v)
	}
	// A terminating signal during a step removes the sandbox before the
	// process dies by it (#1710); the error paths below go through the same
	// guard, so the sandbox is removed once.
	guard := armSandboxGuard()
	defer guard.release()
	guard.track(workspaceOf(wctx))
	for i, step := range plan.Steps {
		if i < e.resumeFrom {
			slog.Debug("Skipping checkpointed step (resume).", "stepIndex", i, "stepUse", step.Uses)
			continue
		}
		if e.progress != nil {
			e.progress(i+1, len(plan.Steps), step.Uses)
		}
		def, ok := e.registry[step.Uses]
		if !ok {
			slog.Error("Unknown step verb.", "stepIndex", i, "stepUse", step.Uses)
			return fmt.Errorf("step %d: unknown step verb %s", i, termsafe.QuoteArgMax(step.Uses, 0))
		}
		// Resolve the step's template against the live Context: params, and the
		// exports earlier steps produced (${workspace}, ${review}), resolve here, where
		// nothing is deferred — so a forward reference (consuming an export
		// before its step has run) is a hard error, never a literal "${...}"
		// handed to a command.
		resolved, err := interpolatePlanStep(wctx, plan.stepTemplate(i))
		if err != nil {
			slog.Error("Failed to resolve step exports.", "stepIndex", i, "stepUse", step.Uses, "error", err)
			guard.cleanup()
			return fmt.Errorf("step %d (%s): %w", i, step.Uses, err)
		}
		slog.Debug("Executing step.", "stepIndex", i, "stepUse", step.Uses)
		if err := def.Runner(ctx, e.run, wctx, resolved); err != nil {
			slog.Error("Step execution failed.", "stepIndex", i, "stepUse", step.Uses, "error", err)
			// A mid-workflow failure skips the explicit teardown step, so best-
			// effort remove the sandbox here to avoid leaking a temp checkout.
			guard.cleanup()
			return fmt.Errorf("step %d (%s): %w", i, step.Uses, err)
		}
		guard.track(workspaceOf(wctx))
		slog.Debug("Step completed.", "stepIndex", i, "stepUse", step.Uses)

		// Checkpoint AFTER the step succeeds — the recorder hashes the plan-time
		// step (params baked in, exports still literal) and durably persists the
		// updated state, so a crash before the next step leaves a resumable mark.
		if e.recorder != nil {
			if err := e.recorder.Record(i, step); err != nil {
				slog.Error("Failed to record step checkpoint.", "stepIndex", i, "stepUse", step.Uses, "error", err)
				// The step succeeded but its checkpoint didn't persist — abort the
				// run like the failure paths above, and tear the sandbox down too so
				// a recorder error doesn't leak the temp workspace the way a runner
				// or interpolation failure wouldn't.
				guard.cleanup()
				return fmt.Errorf("step %d (%s): record checkpoint: %w", i, step.Uses, err)
			}
			slog.Debug("Successfully recorded step checkpoint.", "stepIndex", i, "stepUse", step.Uses)
		}
	}
	slog.Info("Successfully executed workflow plan.", "workflowName", plan.Name, "stepCount", len(plan.Steps))
	return nil
}

// workspaceOf is the ${workspace} wctx holds, "" for none.
func workspaceOf(wctx *Context) string {
	ws, _ := wctx.Get("workspace")
	return ws
}

// cleanupSandbox best-effort removes the ${workspace} temp dir a worktree/clone
// step created, called when a step fails, or a terminating signal arrives
// (sandboxGuard), before the workflow's own teardown step runs. ${workspace} is NOT necessarily a forgectl os.MkdirTemp dir — a
// workflow can seed it as a param, which is why this path reaches the delete
// sink with no gate of its own (#222). sandbox.Teardown enforces the sandbox
// identity itself and returns ErrUnsafeTeardown for anything else; the warn
// below is what surfaces a refusal here. A stale git-worktree registration in
// the source repo is left for a future `git worktree prune` (the full teardown
// lands with the clean-room path).
func cleanupSandbox(ws string) {
	if ws == "" {
		return
	}
	if err := sandbox.Teardown(context.Background(), nil, ws); err != nil {
		slog.Warn("Failed to clean up sandbox.", "workspace", ws, "error", err)
		return
	}
	slog.Debug("Successfully cleaned up sandbox.", "workspace", ws)
}

// notYetWiredStep backs the collect registry entry for the spike (launch's
// stub lives with its module: internal/launch/steps.go).
func notYetWiredStep(context.Context, exec.Runner, *Context, PlanStep) error {
	return ErrNotYetWired
}

// runStep is the arbitrary-command escape hatch: it shells out to step.Cmd
// with step.Args via the injected Runner. Its stdout is never used, so it
// runs through exec.DiscardingRunner when the Runner offers it: a step whose
// command prints more than Run's stdout ceiling then still succeeds.
func runStep(ctx context.Context, run exec.Runner, _ *Context, step PlanStep) error {
	if step.Cmd == "" {
		slog.Warn("Run step missing required cmd field.")
		return errors.New("run step requires cmd")
	}
	// The args are the workflow author's, so the Runner renders them as flag
	// names only (#749), and so does this line: a token in any shape (a
	// clone URL, docker login -p X, curl -u u:X) would otherwise reach the
	// log. --dry-run's plan printout is deliberate review output and still
	// shows them (printPlan, #782). The span also scrubs these values from
	// the stderr the Runner captures, in case the command echoes them.
	ctx = exec.WithOpaqueArgs(ctx, 0, len(step.Args))
	slog.Debug("Running command.", "cmd", redact.Arg(step.Cmd), "args", redact.UserArgs(step.Args))
	if d, ok := run.(exec.DiscardingRunner); ok {
		return d.RunDiscardingStdout(ctx, step.Cmd, step.Args...)
	}
	_, err := run.Run(ctx, step.Cmd, step.Args...)
	return err
}

// newSandboxStep builds the worktree/clone StepRunner: sandbox a repo into a
// fresh os.MkdirTemp dir and export ${workspace} (ADR-0003). The two verbs
// share the runner but differ deliberately: `worktree` (alwaysClone=false)
// uses a cheap `git worktree add` for a local repo — shared object store, a
// .git file pointing back at the source checkout — and falls back to `git
// clone` for a remote; an explicit `clone` (alwaysClone=true) ALWAYS clones,
// even for a local path, so an author's full-isolation request is honored
// rather than silently downgraded to a linked worktree.
func newSandboxStep(alwaysClone bool) StepRunner {
	return func(ctx context.Context, run exec.Runner, wctx *Context, step PlanStep) error {
		dir, err := sandbox.Sandbox(ctx, run, step.Repo, step.Ref, alwaysClone)
		if err != nil {
			return err
		}
		wctx.Set("workspace", dir)
		return nil
	}
}

// teardownStep removes the sandbox dir. It is idempotent: a missing
// ${workspace} value or an already-removed dir is not an error, so teardown
// is safe to run after a partial failure (ADR-0003). A ${workspace} that is
// not a sandbox — a param-supplied path, say — fails the step closed with
// sandbox.ErrUnsafeTeardown rather than deleting it (#222).
func teardownStep(ctx context.Context, run exec.Runner, wctx *Context, _ PlanStep) error {
	workspace, ok := wctx.Get("workspace")
	if !ok || workspace == "" {
		slog.Debug("Teardown: no workspace context, nothing to remove.")
		return nil
	}
	return sandbox.Teardown(ctx, run, workspace)
}
