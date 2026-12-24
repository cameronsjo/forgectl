package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/projects"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface list` shows the workers in a repo's ledger for this herdr session,
// each checked against herdr and git.

// listTimeout bounds the whole list: one herdr probe per worker, and git.
const listTimeout = 60 * time.Second

// Worker states. A herdr error is unreadable, never gone: only a complete
// listing on the server the reference was taken against can prove a
// workspace gone.
const (
	workerPresent    = "present"
	workerGone       = "gone"
	workerUnreadable = "unreadable"
)

// listResult is what `surface list --json` prints. Additive changes only
// (ADR-0008 rule 2).
type listResult struct {
	Repo    string    `json:"repo"`
	Session string    `json:"session"`
	Workers []listRow `json:"workers"`
}

// listRow is one worker. PR state is not here: it needs GitHub, and list is
// polled; `surface status` (T10) carries it.
type listRow struct {
	Name    string       `json:"name"`
	Harness string       `json:"harness,omitempty"`
	Repo    string       `json:"repo"`
	Branch  string       `json:"branch"`
	Stage   worker.Stage `json:"stage"`
	// State is the workspace's state: present, gone, or unreadable.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Orphan marks a worker whose workspace is gone or whose launch never
	// finished: a row the next coordinator should close.
	Orphan bool `json:"orphan"`
	// Finished is true, and ExitCode set, when the worker's program ended
	// cleanly (exit 0 or 130, no signal). State stays "gone": the terminal
	// still needs closing.
	Finished bool `json:"finished,omitempty"`
	ExitCode *int `json:"exit_code,omitempty"`
	// Worktree is where the worker's worktree lives, and WorktreePresent
	// whether git lists it there now.
	Worktree        string `json:"worktree"`
	WorktreePresent bool   `json:"worktree_present"`
	// ReadOnly marks a --read-only worker, which runs in Repo and has no
	// worktree or branch: both fields are empty.
	ReadOnly    bool      `json:"read_only,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	PaneID      string    `json:"pane_id,omitempty"`
	SessionID   string    `json:"session_id,omitempty"`
	Transcript  string    `json:"transcript,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	Marker      string    `json:"marker,omitempty"`
	Failure     string    `json:"failure,omitempty"`
	Recovery    string    `json:"recovery,omitempty"`
	// Posture is the resolved posture the launch recorded: each field, its
	// value and its source. Absent for a row from before forgectl recorded it.
	Posture []worker.PostureSetting `json:"posture,omitempty"`

	// TerminalID is herdr's terminal_id for the pane, which survives a pane
	// move where pane_id renumbers. Read for a present worker under --json
	// only, and absent when that read, or an earlier row's, failed.
	TerminalID string `json:"terminal_id,omitempty"`
}

type listOptions struct {
	Repo string
	// Surface is the worker surface: hc, the default and the only one accepted.
	Surface string
	Orphans bool
	JSON    bool
}

func newSurfaceListCmd(deps module.Deps) *cobra.Command {
	opts := listOptions{}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List a repo's workers, checked against hc and git",
		Long: `list shows every worker in the repo's ledger for the current hc session
(hc:<session>), each checked against hc: present, gone, or unreadable. An hc
error is unreadable, never gone, and close refuses an unreadable worker. list
never starts an hc core: with the worker's core not running, the row is
unreadable and its reason says so.

Workers are herdr-core (hc) terminals: present means the terminal is live
and carries forgectl's forgectl.surface label at the recorded creation time,
and a finished terminal is gone. One whose program exited cleanly (exit 0 or
130, no signal) reads "finished" in the table, and --json keeps state "gone"
and adds "finished": true and "exit_code"; it stays an orphan, so --orphans
lists it and close removes it. --json's terminal_id is the hc address (t7).

A worker launched with --read-only has no branch or worktree: its WORKTREE
column reads "read-only", and --json adds "read_only": true.

--orphans shows only the rows a coordinator should close: those whose
workspace is gone, and those at any stage other than launched (failed,
closed, or a launch that stopped at pending or worktree more than ten
minutes ago). A younger launch may still be running and is never listed.

Exit 0: listed (unreadable workers included). Exit 2: a usage or setup
error, such as a ledger that cannot be read.

  forgectl surface list
  forgectl surface list --orphans --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSurfaceList(cmd, deps, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Repo, "repo", ".", "repository the workers were launched from (project name or path)")
	addWorkerSurfaceFlag(cmd, &opts.Surface)
	cmd.Flags().BoolVar(&opts.Orphans, "orphans", false, "show only workers whose workspace is gone or whose launch never finished")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, `print {"repo","session","workers":[{"name","harness","repo","branch","stage","state","reason","orphan","worktree","worktree_present","workspace_id","pane_id","session_id","transcript","started_at","marker","failure","recovery","posture","read_only","terminal_id"}]} as JSON`)
	return cmd
}

// workerSurface is what the worker verbs ask of either backend's adapter.
type workerSurface interface {
	backend.Closer
	backend.Prober
	terminalReader
	Session() string
}

// workerLedgerContext is a repo's ledger and the adapter for its session.
type workerLedgerContext struct {
	surface workerSurface
	hc      *hcadapter.Adapter
	led     *worker.Ledger
	top     string
}

// openWorkerLedger resolves repo and opens its ledger for the current hc
// session. Every failure is a usage or setup error (exit 2).
func openWorkerLedger(ctx context.Context, warn io.Writer, deps module.Deps, repo string) (*workerLedgerContext, error) {
	return openSurfaceLedger(ctx, warn, deps, repo, workerSurfaceHc)
}

// openSurfaceLedger is openWorkerLedger for the named worker surface (hc only).
// The hc ledger is keyed "hc:<session>".
func openSurfaceLedger(ctx context.Context, warn io.Writer, deps module.Deps, repo, surfaceName string) (*workerLedgerContext, error) {
	if err := checkWorkerSurface(surfaceName); err != nil {
		return nil, err
	}
	adapter, err := newHcAdapter()
	if err != nil {
		return nil, WithExitCode(err, exitUsage)
	}
	hc, ok := adapter.(*hcadapter.Adapter)
	if !ok {
		return nil, errors.New("forgectl: the hc adapter has an unexpected type")
	}
	led, top, err := openRepoLedger(ctx, warn, deps, repo, hc.Session())
	if err != nil {
		return nil, err
	}
	return &workerLedgerContext{surface: hc, hc: hc, led: led, top: top}, nil
}

// openRepoLedger resolves repo to its top and opens that top's ledger for
// session. Every failure is a usage or setup error (exit 2).
//
// A worker's own worktree path resolves to its repository's top while the
// worktree exists (worker.RepoTop), so a caller that names workers by that
// path keeps naming them by it after close removes the worktree. Such a path,
// once it no longer exists, resolves to the top it names, with a note on warn;
// without this, close and forget could never reach the row again
// (forgectl#1456).
func openRepoLedger(ctx context.Context, warn io.Writer, deps module.Deps, repo, session string) (*worker.Ledger, string, error) {
	resolver := projects.New(deps.Runner)
	target, err := resolver.ResolveTarget(repo)
	gone := ""
	if err != nil {
		var ok bool
		if gone, ok = goneWorktreeRepo(repo); !ok {
			return nil, "", WithExitCode(err, exitUsage)
		}
		if target, err = resolver.ResolveTarget(gone); err != nil {
			return nil, "", WithExitCode(err, exitUsage)
		}
	}
	top, err := worker.RepoTop(ctx, deps.Runner, target)
	if err != nil {
		return nil, "", WithExitCode(err, exitUsage)
	}
	if gone != "" {
		if top != target {
			// The directory above the missing worktree is not a repository's
			// top, so the path was never a worker's worktree there.
			return nil, "", WithExitCode(fmt.Errorf("%s does not exist, and %s is not a repository top; pass --repo with the repository's path",
				termsafe.QuotePath(repo), termsafe.QuotePath(gone)), exitUsage)
		}
		_, _ = fmt.Fprintf(warn, "forgectl: note: %s no longer exists; using its repository %s\n", termsafe.QuotePath(repo), termsafe.QuotePath(top))
	}
	led, err := worker.Open(top, session)
	if err != nil {
		return nil, "", WithExitCode(err, exitUsage)
	}
	return led, top, nil
}

// goneWorktreeRepo returns the repository top a --repo value names when the
// value is a worker worktree path (worker.WorktreePath) that does not exist.
// Anything else, including a path that exists but did not resolve, is left
// to the resolver's own error.
func goneWorktreeRepo(repo string) (string, bool) {
	top, ok := worker.TopOfWorktreePath(repo)
	if !ok {
		return "", false
	}
	if _, err := os.Lstat(repo); !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	return top, true
}

func runSurfaceList(cmd *cobra.Command, deps module.Deps, opts listOptions) error {
	w, err := openSurfaceLedger(cmd.Context(), cmd.ErrOrStderr(), deps, opts.Repo, opts.Surface)
	if err != nil {
		return err
	}
	rows, err := w.led.Rows()
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), listTimeout)
	defer cancel()
	listed, err := worker.ListedWorktrees(ctx, deps.Runner, w.top)
	if err != nil {
		// git ran and failed, or ran out of listTimeout: not a bad call, so
		// the code stays "failed" beside the exit status callers know.
		return withJSONCode(WithExitCode(err, exitUsage), jsonCodeFailed)
	}
	now := time.Now()
	res := listResult{Repo: w.top, Session: w.surface.Session(), Workers: []listRow{}}
	var kept []worker.Row
	for _, r := range rows {
		row := reconcileRow(ctx, w.hc.ForWorker(r.HcSocket, r.HcSelection), r, w.top, listed, now)
		if opts.Orphans && !row.Orphan {
			continue
		}
		res.Workers = append(res.Workers, row)
		kept = append(kept, r)
	}
	if opts.JSON {
		// After every probe, so a slow terminal read cannot starve a later
		// row's probe into unreadable.
		fillTerminalIDs(ctx, func(r worker.Row) terminalReader { return w.hc.ForWorker(r.HcSocket, r.HcSelection) }, kept, res.Workers)
	}
	return reportList(cmd, res, opts.JSON)
}

// reconcileRow checks one ledger row against herdr and git.
//
// debt: one Probe per row, each re-reading herdr's readiness and full
// workspace listing; upgrade to one listing per call when the atelier pane
// (P6) polls list.
func reconcileRow(ctx context.Context, probe backend.Prober, r worker.Row, top string, listed map[string]bool, now time.Time) listRow {
	path := worker.WorktreePath(top, r.Name)
	row := listRow{
		Name: r.Name, Harness: r.Harness, Repo: top, Branch: r.Branch, Stage: r.Stage,
		Worktree: path, WorktreePresent: listed[path],
		SessionID: r.SessionID, Transcript: r.Transcript, StartedAt: r.StartedAt,
		Failure: r.Failure, Recovery: r.Recovery, Posture: r.Posture,
	}
	if r.ReadOnly {
		row.ReadOnly, row.Worktree, row.WorktreePresent = true, "", false
	}
	if r.Brief != nil {
		row.Marker = r.Brief.Marker
	}
	row.State, row.Reason = probeWorkspace(ctx, probe, r, &row)
	// A launch still inside its settle window is not an orphan yet: close
	// would refuse it.
	row.Orphan = !launchInFlight(r, now) && (row.State == workerGone || r.Stage != worker.StageLaunched)
	return row
}

// terminalReadTimeoutPerRow bounds one list row's terminal_id read.
const terminalReadTimeoutPerRow = 5 * time.Second

// fillTerminalIDs reads the terminal_id of each present worker in out (rows
// are their ledger rows, index for index). Each read has its own short
// timeout, and the first failed read ends the pass: a herdr that is slow or
// failing for one pane is likely so for the next, and the ids are a
// convenience, so the rest are left out rather than waited on.
func fillTerminalIDs(ctx context.Context, readerFor func(worker.Row) terminalReader, rows []worker.Row, out []listRow) {
	for i := range out {
		if out[i].State != workerPresent {
			continue
		}
		id, err := rowTerminalID(ctx, readerFor(rows[i]), rows[i])
		if err != nil {
			return
		}
		out[i].TerminalID = id
	}
}

// rowTerminalID reads the terminal_id of a present worker's pane, under its
// own timeout.
func rowTerminalID(ctx context.Context, tr terminalReader, r worker.Row) (string, error) {
	ref, err := backend.DecodeRef(r.Ref)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, terminalReadTimeoutPerRow)
	defer cancel()
	return tr.TerminalID(ctx, ref)
}

// probeWorkspace probes the row's workspace. A row with no reference never
// started one. An identity mismatch is unreadable: a workspace id that does
// not carry our marker, or our marker on another id, cannot prove ours is
// gone. A restarted herdr session is not a mismatch here: the adapter is
// ledger-bound, so a workspace the new server does not hold is gone.
func probeWorkspace(ctx context.Context, probe backend.Prober, r worker.Row, row *listRow) (string, string) {
	if len(r.Ref) == 0 {
		if r.Recovery != "" {
			return workerGone, "no workspace was recorded; a failed launch may have left one labeled " + r.Recovery
		}
		return workerGone, "no workspace was recorded"
	}
	ref, err := backend.DecodeRef(r.Ref)
	if err != nil {
		return workerUnreadable, "the ledger reference does not decode"
	}
	// A saved cmux or Rex reference still decodes, but nothing drives either
	// now, so no adapter is asked about it.
	if kind := ref.Kind(); kind == backend.KindCmux || kind == backend.KindRex {
		return workerUnreadable, "the worker's surface, " + ref.Kind().String() + ", is no longer supported"
	}
	if id, err := ref.HerdrIdentity(); err == nil {
		row.WorkspaceID, row.PaneID = id.Workspace(), id.Pane()
	}
	res := probe.Probe(ctx, ref)
	switch res.State() {
	case backend.ProbePresent:
		if res.Restored() {
			return workerPresent, "the herdr server behind this session changed (a restart or a live handoff) and holds the workspace again; " +
				"after a restart the worker is gone, after a handoff it may still be running: check with herdr agent read before closing"
		}
		return workerPresent, ""
	case backend.ProbeGone:
		if code, ok := res.Finished(); ok {
			row.Finished, row.ExitCode = true, &code
			return workerGone, "finished; close it with `forgectl surface close " + r.Name + "`"
		}
		return workerGone, "the " + ref.Kind().String() + " " + surfaceNoun(ref) + " is gone"
	case backend.ProbeIdentityMismatch:
		return workerUnreadable, "the workspace cannot be proven to be forgectl's (" + causeText(res) + ")"
	default:
		if down := coreDownCause(res); down != "" {
			return workerUnreadable, down
		}
		return workerUnreadable, ref.Kind().String() + " could not be read (" + causeText(res) + ")"
	}
}

// coreDownCause is the reason for a result whose cause is an hc core that is
// not running, and "" for any other.
func coreDownCause(r interface {
	Cause() (backend.StartCause, bool)
}) string {
	if c, ok := r.Cause(); ok {
		if down := hcadapter.CoreDown(c); down != nil {
			return down.Error()
		}
	}
	return ""
}

func causeText(r interface {
	Cause() (backend.StartCause, bool)
}) string {
	if c, ok := r.Cause(); ok {
		return c.Error()
	}
	return "no cause recorded"
}

func reportList(cmd *cobra.Command, r listResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, r)
	}
	if len(r.Workers) == 0 {
		_, err := fmt.Fprintln(out, "no workers")
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "NAME\tSTATE\tSTAGE\tHARNESS\tBRANCH\tWORKTREE\tNOTE"); err != nil {
		return err
	}
	for _, w := range r.Workers {
		wt, branch := "present", w.Branch
		switch {
		case w.ReadOnly:
			wt, branch = "read-only", "-"
		case !w.WorktreePresent:
			wt = "none"
		}
		note := w.Reason
		if w.Orphan {
			note = strings.TrimSpace("orphan " + note)
		}
		state := w.State
		if w.Finished {
			state = "finished"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			termsafe.SafeLineMax(w.Name, 64), state, termsafe.SafeLineMax(string(w.Stage), 16),
			termsafe.SafeLineMax(w.Harness, 16), termsafe.SafeLineMax(branch, 80), wt,
			termsafe.SafeLineMax(note, 200)); err != nil {
			return err
		}
	}
	return tw.Flush()
}
