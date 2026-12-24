package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/merge"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface close <name>` closes a worker's hc terminal, then removes its
// worktree only when that provably loses no work. It never deletes the branch.

const (
	closeTimeout = 60 * time.Second
	// removeTimeout bounds `git worktree remove` on its own clock, so the
	// deadline of the steps before it cannot kill git partway through a
	// deletion and leave a half-removed worktree.
	removeTimeout = 2 * time.Minute
	// mergeProofTimeout bounds the one GitHub read close may make. Running
	// out keeps the worktree.
	mergeProofTimeout = 15 * time.Second
	// launchSettleAfter is how long a launch may sit at stage pending or
	// worktree before list calls it an orphan and close acts on it. A launch
	// moves past both in seconds; a younger row may be one still running.
	launchSettleAfter = 10 * time.Minute
)

// What close did to the workspace.
const (
	closeWorkspaceClosed   = "closed"
	closeWorkspaceGone     = "already-gone"
	closeWorkspaceEarlier  = "closed-earlier"
	closeWorkspaceNone     = "none"
	closeWorkspaceRefused  = "refused"
	closeWorktreeRemoved   = "removed"
	closeWorktreeKept      = "kept"
	closeWorktreeGone      = "gone"
	closeWorktreeNone      = "none"
	closeWorktreeUntouched = "untouched"

	// Preview values (--dry-run): what close would do, not what it did.
	closeWorkspaceWouldClose = "would-close"
	closeWorktreeWouldRemove = "would-remove"
	closeWorktreeWouldKeep   = "would-keep"
)

// closeResult is what `surface close --json` prints. Additive changes only
// (ADR-0008 rule 2).
type closeResult struct {
	Name   string `json:"name"`
	Branch string `json:"branch"`
	// Closed is false only when close refused: the workspace could not be
	// proven closed or gone, so nothing was touched.
	Closed    bool   `json:"closed"`
	Workspace string `json:"workspace"`
	Worktree  string `json:"worktree"`
	// KeptBecause names every removal check that failed, or --keep-worktree.
	KeptBecause []string `json:"kept_because,omitempty"`
	// Forgotten reports that the ledger row was removed: the workspace is
	// closed and no worktree remains.
	Forgotten bool   `json:"forgotten"`
	Reason    string `json:"reason,omitempty"`
	Note      string `json:"note,omitempty"`
}

type closeOptions struct {
	Repo string
	// Surface is the worker surface: hc, the default and the only one accepted.
	Surface      string
	Name         string
	KeepWorktree bool
	JSON         bool
	DryRun       bool
}

func newSurfaceCloseCmd(deps module.Deps) *cobra.Command {
	opts := closeOptions{}
	cmd := &cobra.Command{
		Use:   "close <name>",
		Short: "Close a worker's workspace; remove its worktree only if no work is lost",
		Long: `close closes the named worker's hc terminal, then removes its worktree
when all of these hold, and keeps it otherwise, naming each check that failed:

  - git status --porcelain --ignored is empty (ignored files count as work)
  - HEAD is on a branch
  - the branch has no commits missing from its upstream, or, with no
    upstream, none beyond the commit the worktree started at or a merged
    pull request from the branch (not a fork's) whose head commit is HEAD
  - no stash entry was made on the branch

The pull request is read with gh, and only when unpushed commits are the one
thing keeping the worktree: a squash merge that deleted the remote branch
leaves it that way. A gh failure keeps the worktree.

A worker launched with --read-only has no worktree or branch: close closes its
terminal, reads no worktree, and reports the worktree as "none".

The branch is never deleted. The worktree path comes from git worktree list,
never from the ledger. close works on a worker at any stage, so it cleans up
after a launch that died partway. It refuses, touching nothing, when hc
cannot be read, when the terminal cannot be proven to be forgectl's, or
when the row is a launch at pending or worktree less than ten minutes old,
which may still be running. A row at stage closed skips hc. close never starts
an hc core: when the one the worker was launched on is not running it refuses,
saying so; start it with hc server status, then close again.

close runs hc kill (while the program still runs) and then
hc rm, only on a terminal whose forgectl.surface label, creation time and hc
core all match the ledger's reference. Anything else is refused. The terminal
check (address, creation time, label) runs again between kill and rm, which
narrows (but cannot close) the window in which a terminal that took the
worker's address could be removed. A terminal whose label changed after kill
is kept, and close names the hc rm to run before closing again.

When the workspace is closed and no worktree remains, the ledger row is
removed. A kept worktree keeps the row at stage "closed"; run close again
once the work is saved.

--dry-run runs the checks that need no write (the launch-in-flight refusal, the
ledger stage, and the read-only worktree inspection, its gh read included) and
prints what close would do, changing nothing: hc is not asked, so it cannot say whether hc
would refuse, and a workspace that would be closed reads "would-close". It
exits 1 where close would refuse, so close --dry-run && close stops where
close would. git status runs without optional locks, so the preview takes no
index.lock; a worktree in the middle of a rebase or bisect can list as a
detached HEAD, which keeps it (would-keep). With --json it prints {"name","branch","dry_run","refused",
"workspace","worktree","kept_because","would_forget","reason","note"}.

Exit 0: the workspace is closed or gone (the worktree may be kept). Exit 1:
refused. Exit 2: a usage or setup error.

  forgectl surface close fix-login
  forgectl surface close fix-login --keep-worktree --json
  forgectl surface close fix-login --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			return runSurfaceClose(cmd, deps, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Repo, "repo", ".", "repository the worker was launched from (project name or path)")
	addWorkerSurfaceFlag(cmd, &opts.Surface)
	cmd.Flags().BoolVar(&opts.KeepWorktree, "keep-worktree", false, "close the workspace and keep the worktree")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, `print {"name","branch","closed","workspace","worktree","kept_because","forgotten","reason","note"} as JSON (with --dry-run, the preview's keys)`)
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "print what close would do and change nothing (hc is not asked)")
	return cmd
}

func runSurfaceClose(cmd *cobra.Command, deps module.Deps, opts closeOptions) error {
	if err := refuseInDrainWorker(os.Getenv, "surface close"); err != nil {
		return err
	}
	if err := worker.ValidName(opts.Name); err != nil {
		return WithExitCode(fmt.Errorf("name: %w", err), exitUsage)
	}
	w, err := openSurfaceLedger(cmd.Context(), cmd.ErrOrStderr(), deps, opts.Repo, opts.Surface)
	if err != nil {
		return err
	}
	rows, err := w.led.Rows()
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	row, ok := findRow(rows, opts.Name)
	if !ok {
		return WithExitCode(fmt.Errorf("no worker named %q in this repo's ledger; forgectl surface list shows the workers", opts.Name), exitUsage)
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), closeTimeout)
	defer cancel()
	if opts.DryRun {
		return renderClosePlan(cmd.OutOrStdout(), planClose(ctx, row, opts.KeepWorktree, time.Now(), func(ctx context.Context) (worker.WorktreeFacts, error) {
			return inspectForClose(ctx, deps.Runner, w.top, row)
		}), opts.JSON)
	}
	res := closeWorker(ctx, row, opts.KeepWorktree, time.Now(), realCloseSteps(deps.Runner, w.hc.ForWorker(row.HcSocket, row.HcSelection), w.led, w.top, row))
	return reportClose(cmd, res, opts.JSON)
}

// realCloseSteps wires close's steps to herdr, git and the ledger for row in
// the repository top.
func realCloseSteps(run exec.Runner, herdr backend.Closer, led *worker.Ledger, top string, row worker.Row) closeSteps {
	return closeSteps{
		close: herdr.Close,
		// The worktree is found by name, so inspect and remove each check
		// first that the ledger row is still the one close read: a close or
		// relaunch under the same name while the workspace closed leaves the
		// new launch's worktree alone.
		inspect: func(ctx context.Context) (worker.WorktreeFacts, error) {
			if why := ledgerRowChanged(led, row); why != "" {
				return worker.WorktreeFacts{}, errors.New(why)
			}
			return inspectForClose(ctx, run, top, row)
		},
		remove: func(ctx context.Context, path string) error {
			if why := ledgerRowChanged(led, row); why != "" {
				return errors.New(why)
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
			defer cancel()
			return worker.RemoveWorktree(ctx, run, top, path)
		},
		// Both act only on the row close read: a launch that reused the name
		// meanwhile is left alone.
		forget: func() error { return led.RemoveIf(row.Name, worker.SameRow(row)) },
		// markClosed records closed_at the first time only: a later close
		// that keeps the worktree again leaves the first close time.
		markClosed: func(now time.Time) error {
			return led.UpdateIf(row.Name, worker.SameRow(row), func(r *worker.Row) {
				r.Stage = worker.StageClosed
				if r.ClosedAt == nil {
					at := now.UTC().Truncate(time.Second)
					r.ClosedAt = &at
				}
			})
		},
	}
}

// inspectForClose reads row's worktree from git and, when commits that look
// unpushed are all that would keep it, asks GitHub for a merged pull request
// at its tip, then reads the worktree again. Anything short of that proof, a
// gh failure included, leaves the facts as git gave them, which keeps the
// worktree.
func inspectForClose(ctx context.Context, run exec.Runner, top string, row worker.Row) (worker.WorktreeFacts, error) {
	facts, err := worker.InspectWorktree(ctx, run, top, row.Name, row.Base)
	if err != nil || !facts.NeedsMergeProof() {
		return facts, err
	}
	ghCtx, cancel := context.WithTimeout(ctx, mergeProofTimeout)
	defer cancel()
	gh := merge.Reader{GH: githubauth.Runner(run, githubauth.DefaultHost)}
	number, err := gh.MergedAtTip(ghCtx, prRow(row), facts.Branch, facts.Tip)
	switch {
	case errors.Is(err, merge.ErrNoRecordedRepo):
		slog.Debug("Skipping the merged pull request check; the ledger row records no GitHub repository.", "worker", row.Name)
	case err != nil:
		slog.Warn("Could not check GitHub for a merged pull request; keeping the worktree.", "worker", row.Name, "error", termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen))
	}
	if number == 0 {
		return facts, nil
	}
	// The read can take seconds, and git worktree remove deletes ignored files
	// and drops a detached HEAD without refusing. Judge the worktree as it is
	// now, and count the proof only for the branch and commit it was read for.
	now, err := worker.InspectWorktree(ctx, run, top, row.Name, row.Base)
	if err == nil && now.Branch == facts.Branch && now.Tip == facts.Tip {
		now.MergedPR = number
	}
	return now, err
}

func findRow(rows []worker.Row, name string) (worker.Row, bool) {
	for _, r := range rows {
		if r.Name == name {
			return r, true
		}
	}
	return worker.Row{}, false
}

// closeSteps are close's I/O, injected so the order and the refusals can be
// tested without herdr or git.
type closeSteps struct {
	close      func(context.Context, backend.Ref) backend.CloseResult
	inspect    func(context.Context) (worker.WorktreeFacts, error)
	remove     func(context.Context, string) error
	forget     func() error
	markClosed func(time.Time) error
}

// workspaceDecision is what the ledger row alone decides about the workspace:
// refuse, skip herdr (an earlier close, or nothing was ever created), or ask
// herdr to close ref. closeWorker and planClose both read it, so the preview
// and the real close cannot decide differently.
type workspaceDecision struct {
	// refuse, when set, is the reason close refuses and touches nothing.
	refuse string
	// state is the workspace outcome when herdr is not asked.
	state string
	// ref is the workspace to close when ask is true.
	ref backend.Ref
	ask bool
	// note is advice for the operator, carried to the result.
	note string
}

// decideWorkspace decides the workspace step from the row and the clock.
func decideWorkspace(row worker.Row, now time.Time) workspaceDecision {
	if launchInFlight(row, now) {
		return workspaceDecision{refuse: fmt.Sprintf("its launch may still be running (stage %s, started %s ago); retry after %s", row.Stage, now.Sub(row.StartedAt).Truncate(time.Second), launchSettleAfter)}
	}
	switch {
	case row.Stage == worker.StageClosed:
		// An earlier close closed the workspace and kept the worktree. herdr
		// is not asked again: there is nothing left there to close.
		return workspaceDecision{state: closeWorkspaceEarlier}
	case len(row.Ref) == 0:
		d := workspaceDecision{state: closeWorkspaceNone}
		if row.Recovery != "" {
			d.note = "a failed launch may have left an hc terminal labeled " + row.Recovery +
				"; forgectl cannot prove it is its own, so end it with hc if it is still there"
		}
		return d
	}
	ref, err := backend.DecodeRef(row.Ref)
	if err != nil {
		return workspaceDecision{refuse: "the ledger reference does not decode"}
	}
	return workspaceDecision{ref: ref, ask: true}
}

// worktreeDecision is what the inspected worktree decides: keep it (and why),
// find it gone, or remove it at path.
type worktreeDecision struct {
	// outcome is closeWorktreeKept, closeWorktreeGone, closeWorktreeNone (a
	// read-only worker) or closeWorktreeRemoved;
	// closeWorktreeRemoved here means "remove it", and closeWorker turns a
	// failed removal into kept.
	outcome string
	path    string
	because []string
}

// decideWorktree decides the worktree step. inspect is called only when the
// worktree is not being kept anyway, so --keep-worktree never reads git. A
// read-only worker has no worktree, and one found under its name is somebody
// else's, so git is not read for it at all.
func decideWorktree(ctx context.Context, row worker.Row, keep bool, inspect func(context.Context) (worker.WorktreeFacts, error)) worktreeDecision {
	if row.ReadOnly {
		return worktreeDecision{outcome: closeWorktreeNone}
	}
	if keep {
		return worktreeDecision{outcome: closeWorktreeKept, because: []string{"--keep-worktree"}}
	}
	facts, err := inspect(ctx)
	switch {
	case err != nil:
		return worktreeDecision{outcome: closeWorktreeKept, because: []string{"git could not be read: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)}}
	case !facts.Present():
		return worktreeDecision{outcome: closeWorktreeGone}
	}
	if blockers := worker.RemovalBlockers(facts); len(blockers) > 0 {
		return worktreeDecision{outcome: closeWorktreeKept, because: blockers}
	}
	return worktreeDecision{outcome: closeWorktreeRemoved, path: facts.Path}
}

// keepsRow reports whether the ledger row stays: a kept worktree keeps it (at
// stage closed); anything else forgets it.
func (d worktreeDecision) keepsRow() bool { return d.outcome == closeWorktreeKept }

// closeWorker closes the workspace first, so the harness stops before its
// worktree is judged, then decides the worktree, then the ledger row.
func closeWorker(ctx context.Context, row worker.Row, keepWorktree bool, now time.Time, s closeSteps) closeResult {
	res := closeResult{Name: row.Name, Branch: row.Branch, Worktree: closeWorktreeUntouched}
	refuse := func(reason string) closeResult {
		res.Closed, res.Workspace, res.Reason = false, closeWorkspaceRefused, reason
		return res
	}

	ws := decideWorkspace(row, now)
	if ws.refuse != "" {
		return refuse(ws.refuse)
	}
	res.Note = ws.note
	if ws.ask {
		cr := s.close(ctx, ws.ref)
		switch cr.State() {
		case backend.CloseClosed:
			res.Workspace = closeWorkspaceClosed
		case backend.CloseAlreadyGone:
			res.Workspace = closeWorkspaceGone
		case backend.CloseIdentityMismatch:
			return refuse("the workspace cannot be proven to be forgectl's (" + causeText(cr) + ")")
		case backend.CloseUnreadable:
			if down := coreDownCause(cr); down != "" {
				return refuse(down)
			}
			return refuse(ws.ref.Kind().String() + " could not be read (" + causeText(cr) + ")")
		default:
			if hint := hcRelabeledHint(ws.ref, cr); hint != "" {
				return refuse(hint)
			}
			return refuse(ws.ref.Kind().String() + " did not close the " + surfaceNoun(ws.ref) + " (" + causeText(cr) + ")")
		}
	} else {
		res.Workspace = ws.state
	}
	res.Closed = true

	wt := decideWorktree(ctx, row, keepWorktree, s.inspect)
	res.Worktree, res.KeptBecause = wt.outcome, wt.because
	if wt.outcome == closeWorktreeRemoved {
		if err := s.remove(ctx, wt.path); err != nil {
			res.Worktree = closeWorktreeKept
			res.KeptBecause = []string{termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)}
		}
	}

	if res.Worktree == closeWorktreeKept {
		if err := s.markClosed(now); err != nil {
			res.Note = joinNote(res.Note, "the ledger row could not be marked closed: "+termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen))
		}
		return res
	}
	if err := s.forget(); err != nil && !errors.Is(err, worker.ErrNoRow) {
		res.Note = joinNote(res.Note, "the ledger row could not be removed: "+termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen))
		return res
	}
	res.Forgotten = true
	return res
}

// planClose is closeWorker's --dry-run: the same two decisions (decideWorkspace
// and decideWorktree), with herdr not asked and nothing removed. It reads the
// worktree (inspect is read-only) and changes nothing.
func planClose(ctx context.Context, row worker.Row, keepWorktree bool, now time.Time, inspect func(context.Context) (worker.WorktreeFacts, error)) closePlan {
	plan := closePlan{Name: row.Name, Branch: row.Branch, DryRun: true, Worktree: closeWorktreeUntouched}
	ws := decideWorkspace(row, now)
	if ws.refuse != "" {
		plan.Refused, plan.Workspace, plan.Reason = true, closeWorkspaceRefused, ws.refuse
		return plan
	}
	plan.Note = ws.note
	if ws.ask {
		plan.Workspace = closeWorkspaceWouldClose
	} else {
		plan.Workspace = ws.state
	}

	wt := decideWorktree(ctx, row, keepWorktree, inspect)
	plan.KeptBecause = wt.because
	switch wt.outcome {
	case closeWorktreeRemoved:
		plan.Worktree = closeWorktreeWouldRemove
	case closeWorktreeKept:
		plan.Worktree = closeWorktreeWouldKeep
	default:
		plan.Worktree = wt.outcome
	}
	plan.WouldForget = !wt.keepsRow()
	return plan
}

// launchInFlight reports a row whose launch may still be running: stage
// pending or worktree, started less than launchSettleAfter ago.
func launchInFlight(row worker.Row, now time.Time) bool {
	if row.Stage != worker.StagePending && row.Stage != worker.StageWorktree {
		return false
	}
	return now.Sub(row.StartedAt) < launchSettleAfter
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// reportClose prints the result; a refusal is exit 1.
func reportClose(cmd *cobra.Command, r closeResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		if err := writeJSON(out, r); err != nil {
			return err
		}
		if !r.Closed {
			return newSilentCodedError(1)
		}
		return nil
	}
	if !r.Closed {
		return WithExitCode(fmt.Errorf("worker %s: close refused, nothing was touched: %s", termsafe.SafeLineMax(r.Name, 64), termsafe.SafeLineMax(r.Reason, 300)), exitFailed)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: workspace %s, worktree %s", termsafe.SafeLineMax(r.Name, 64), r.Workspace, r.Worktree)
	if r.Forgotten {
		b.WriteString(", ledger row removed")
	}
	if r.Branch != "" {
		fmt.Fprintf(&b, "; branch %s left as is", termsafe.SafeLineMax(r.Branch, 120))
	}
	b.WriteString("\n")
	for _, k := range r.KeptBecause {
		fmt.Fprintf(&b, "  kept: %s\n", termsafe.SafeLineMax(k, 300))
	}
	if r.Note != "" {
		fmt.Fprintf(&b, "  note: %s\n", termsafe.SafeLineMax(r.Note, 300))
	}
	_, err := fmt.Fprint(out, b.String())
	return err
}

// hcRelabeledHint names the way out when hc close sent kill but kept the
// terminal because its forgectl.surface label changed after kill (the only
// failed close an hc adapter classifies as an identity mismatch). A cause
// renders its class and nothing else, so the hint is built here.
func hcRelabeledHint(ref backend.Ref, cr backend.CloseResult) string {
	if ref.Kind() != backend.KindHc || cr.State() != backend.CloseFailed {
		return ""
	}
	if c, ok := cr.Cause(); !ok || c.Class() != backend.FailureIdentityMismatch {
		return ""
	}
	id, err := ref.HcIdentity()
	if err != nil {
		return ""
	}
	return "the terminal was sent hc kill, but its forgectl.surface label changed, so it was not removed; " +
		"remove it with hc rm " + id.Terminal() + ", then run surface close again"
}

// ledgerRowChanged returns why the ledger's row named led.Name is no longer
// led (worker.SameRow), or "" when it still is.
func ledgerRowChanged(ledger interface{ Rows() ([]worker.Row, error) }, led worker.Row) string {
	rows, err := ledger.Rows()
	if err != nil {
		return "the ledger could not be read again before the close: " + err.Error()
	}
	same := worker.SameRow(led)
	for _, r := range rows {
		if r.Name == led.Name {
			if same(r) {
				return ""
			}
			return "the ledger row changed since the closer read it (closed or relaunched by hand); the close waits for the next read"
		}
	}
	return "the ledger row is gone since the closer read it"
}
