package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tui"
	"github.com/cameronsjo/forgectl/internal/workerwatch"
	"github.com/cameronsjo/forgectl/internal/workerwatch/ghsource"
)

// `surface watch` is a live, read-only view of chief-of-staff workers in hc.

const (
	defaultWatchInterval = 5 * time.Second
	minWatchInterval     = 2 * time.Second
	// maxWorkersFileBytes caps the workers file read.
	maxWorkersFileBytes = 1 << 20
	// watchSnapshotTimeout bounds the one collect --json or a pipe runs.
	watchSnapshotTimeout = 2 * time.Minute
)

var errWatchNoSource = errors.New("surface watch needs --workers FILE, --cos, or both")

type watchOptions struct {
	Workers  string
	Cos      bool
	JSON     bool
	Stream   bool
	Interval time.Duration
	GHTTL    time.Duration
}

// watchRuntime is the seam `surface watch` is tested through.
type watchRuntime struct {
	stdoutIsTerminal func(io.Writer) bool
	stdinIsTerminal  func(io.Reader) bool
	newCollector     func(opts watchOptions, entries []workerwatch.Entry, notes []string, hc workerwatch.CLI) *workerwatch.Collector
	// hc builds the watch's hc client. A missing hc is not an error: the
	// client reports hc_unavailable. Any other failure (an HC_SESSION the
	// adapter refuses) is.
	hc  func() (workerwatch.CLI, error)
	run func(ctx context.Context, opts tui.WorkersOptions) error
}

func productionWatchRuntime(deps module.Deps) watchRuntime {
	return watchRuntime{
		stdoutIsTerminal: docsReadOutputIsTerminal,
		stdinIsTerminal:  docsReadInputIsTerminal,
		hc:               productionWatchHC,
		newCollector: func(opts watchOptions, entries []workerwatch.Entry, notes []string, hc workerwatch.CLI) *workerwatch.Collector {
			return &workerwatch.Collector{
				HC:      hc,
				Git:     ghsource.GitCLI{Run: deps.Runner},
				GH:      &ghsource.GitHub{Run: githubauth.Runner(deps.Runner, githubauth.DefaultHost)},
				Reports: workerwatch.ScanReportDir,
				Entries: entries,
				Notes:   notes,
				Cos:     opts.Cos,
				GHTTL:   opts.GHTTL,
				// The same allowlist forgectl sweep counts markers by.
				Reviewers: deps.Cfg.Sweep.Reviewers,
			}
		},
		run: tui.RunWorkers,
	}
}

// productionWatchHC builds the watch's hc client over the same adapter the
// worker verbs use (newHcClient). With hc not on PATH it is not an error:
// the client keeps looking hc up (lazyWatchSource) and reports it missing
// until then.
func productionWatchHC() (workerwatch.CLI, error) {
	src, err := findWatchSource()
	switch {
	case errors.Is(err, workerwatch.ErrNoHC):
		return workerwatch.CLI{Source: &lazyWatchSource{find: findWatchSource}}, nil
	case err != nil:
		return workerwatch.CLI{}, fmt.Errorf("surface watch: %w", err)
	}
	return workerwatch.CLI{Source: src}, nil
}

// findWatchSource looks hc up and builds the watch's source over it. hc
// not on PATH is workerwatch.ErrNoHC.
func findWatchSource() (workerwatch.Source, error) {
	a, err := newHcClient()
	if errors.Is(err, errHcNotOnPath) {
		return nil, workerwatch.ErrNoHC
	}
	if err != nil {
		return nil, err
	}
	return hcWatchSource{a: a, stream: exec.OSRunner{}}, nil
}

func newSurfaceWatchCmd(deps module.Deps) *cobra.Command {
	return newSurfaceWatchCmdWith(deps.Theme, productionWatchRuntime(deps))
}

func newSurfaceWatchCmdWith(th theme.Theme, rt watchRuntime) *cobra.Command {
	opts := watchOptions{}
	cmd := &cobra.Command{
		Use:   "watch --workers FILE | --cos",
		Short: "Watch chief-of-staff workers live: status, reports, PRs",
		Long: `watch shows one row per chief-of-staff worker running in hc (herdr-core):
its hc address, the status the agent reports about itself, its age and
model, the report files in its brief dir (which end in REPORT-COMPLETE,
and the newest), and its PR: number, head, CI rollup and the latest
cadence-review marker. A blocked worker is marked NEEDS YOU, with the hc
command that shows its dialog. The selected row's screen is shown below
the table and re-read every 2s.

watch only reads. It never sends keys, kills, or briefs a terminal, and
it strips escape sequences from worker screens before showing them.

Workers come from --workers, a file of name|worktree|brief dir lines (the
chief-of-staff workers file), and with --cos from every live hc terminal
named cos-*. Updates follow hc events; if the stream ends, watch polls
every --interval. GitHub is read once per worker per --gh-ttl, at most two
reads per refresh.

Off a terminal it prints one plain snapshot; --json prints one snapshot
as JSON; --stream prints one typed NDJSON event per worker transition
(suitable for Claude Code's Monitor tool, with no raw pane text).

A worker whose program exited cleanly (exit 0 or 130, no signal) reads
"finished"; one that exited any other way reads "exited". A worker whose last
read was a clean finish and which hc then removed reads "finished, removed".
One last seen live at any status, "done" included, that disappears reads
"gone", and so does any worker when the watch started after its removal: the
watch has no history to tell them apart. --json adds "finished", "exit_code"
and "removed" to those rows.

Keys: up/down (or j/k) select, r refresh now, q quit.

REVIEW sums cadence-review markers the way forgectl sweep does: crit and
imp over every marker at the PR's head, counting only [sweep] reviewers
when that list is set. With the list empty, every reviewer name counts
(sweep counts none and refuses to run), so the watch errs alarming.
STATUS and REVIEW are claims: the agent reports its own status, and any
session on your gh login can post a marker. Press ? in the view for the
full key and column list. The view needs a terminal of at least 30x7.

Exit 0: the view closed, the stream ended on cancel, or the snapshot
printed. Exit 1: the snapshot printed, but hc could not be read at all
(not on PATH, or every read failed; hc_unavailable says which). Exit 2:
a usage error, the workers file could not be read, or HC_SESSION is not
a session forgectl accepts (1-64 letters, digits, '-', '_' or '.');
nothing is printed then.

  forgectl surface watch --workers workers.txt
  forgectl surface watch --cos
  forgectl surface watch --cos --json
  forgectl surface watch --cos --stream`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSurfaceWatch(cmd, th, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Workers, "workers", "", "chief-of-staff workers file (name|worktree|brief dir per line)")
	cmd.Flags().BoolVar(&opts.Cos, "cos", false, "also watch every live hc terminal named cos-*")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, `print one snapshot as JSON: {"taken","workers":[...],"notes"}`)
	cmd.Flags().BoolVar(&opts.Stream, "stream", false, "stream typed NDJSON transition events (driven by hc events, falling back to --interval)")
	cmd.Flags().DurationVar(&opts.Interval, "interval", defaultWatchInterval, fmt.Sprintf("poll interval when hc events are unavailable (at least %s)", minWatchInterval))
	cmd.Flags().DurationVar(&opts.GHTTL, "gh-ttl", workerwatch.DefaultGHTTL, fmt.Sprintf("how long a worker's GitHub read is reused (at least %s)", workerwatch.MinGHTTL))
	return cmd
}

func runSurfaceWatch(cmd *cobra.Command, th theme.Theme, rt watchRuntime, opts watchOptions) error {
	if opts.Workers == "" && !opts.Cos {
		return WithExitCode(errWatchNoSource, exitUsage)
	}
	if opts.JSON && opts.Stream {
		return WithExitCode(errors.New("--json and --stream cannot be used together"), exitUsage)
	}
	if opts.Interval < minWatchInterval {
		return WithExitCode(fmt.Errorf("--interval must be at least %s", minWatchInterval), exitUsage)
	}
	if opts.GHTTL < workerwatch.MinGHTTL {
		return WithExitCode(fmt.Errorf("--gh-ttl must be at least %s", workerwatch.MinGHTTL), exitUsage)
	}
	var entries []workerwatch.Entry
	var notes []string
	if opts.Workers != "" {
		var err error
		entries, notes, err = readWorkersFile(opts.Workers)
		if err != nil {
			return WithExitCode(err, exitUsage)
		}
	}
	hc, err := rt.hc()
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	c := rt.newCollector(opts, entries, notes, hc)

	if opts.Stream {
		return streamWatchEvents(cmd.Context(), cmd.OutOrStdout(), c, hc, opts.Interval)
	}

	interactive := !opts.JSON && rt.stdoutIsTerminal(cmd.OutOrStdout()) && rt.stdinIsTerminal(cmd.InOrStdin()) && !termIsDumb()
	if !interactive {
		ctx, cancel := context.WithTimeout(cmd.Context(), watchSnapshotTimeout)
		defer cancel()
		snap := c.Collect(ctx, false)
		var err error
		if opts.JSON {
			err = writeJSON(cmd.OutOrStdout(), snap)
		} else {
			err = writeWatchPlain(cmd.OutOrStdout(), snap)
		}
		if err == nil && snap.HCUnavailable != "" {
			// The verdict is already on stdout (hc_unavailable, or a note).
			return newSilentCodedError(exitFailed)
		}
		return err
	}
	return rt.run(cmd.Context(), tui.WorkersOptions{
		Collect: c.Collect,
		Read:    hc.Read,
		Events:  hc.Events,
		Poll:    opts.Interval,
		Theme:   th,
	})
}

func readWorkersFile(path string) ([]workerwatch.Entry, []string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the operator names the file to read; it is only parsed
	if err != nil {
		return nil, nil, fmt.Errorf("open the workers file %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	lr := &io.LimitedReader{R: f, N: maxWorkersFileBytes + 1}
	entries, notes, err := workerwatch.ParseWorkers(lr)
	if lr.N <= 0 {
		notes = append(notes, fmt.Sprintf("the workers file is over %d bytes; only its start was read, and its last line may be cut", maxWorkersFileBytes))
	}
	if cerr := f.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read the workers file %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	return entries, notes, nil
}

// writeWatchPlain is the off-terminal snapshot: one line per worker, then
// any notes. Every worker-supplied value is escaped.
func writeWatchPlain(out io.Writer, snap workerwatch.Snapshot) error {
	var b strings.Builder
	for _, w := range snap.Workers {
		status := w.Status
		switch {
		case w.Gone() && w.Removed:
			status = "finished, removed"
		case w.Gone():
			status = "gone"
		case w.HCError != "":
			status = "unread"
		case w.Finished:
			status = "finished"
		case w.State == "finished":
			status = "exited"
		case status == "":
			status = "-"
		}
		if w.NeedsYou() {
			status += " NEEDS-YOU"
		}
		pr := "-"
		if w.PR != nil {
			pr = fmt.Sprintf("#%d", w.PR.Number)
			if len(w.PR.Head) >= 7 {
				pr += "@" + w.PR.Head[:7]
			}
			if w.PR.Checks != "" {
				pr += " ci=" + strings.ToLower(w.PR.Checks)
			}
			switch r := w.PR.Review; {
			case r == nil:
				pr += " review=none"
			case r.AtHead == 0:
				pr += " review=stale"
			default:
				pr += fmt.Sprintf(" review crit=%d imp=%d markers=%d", r.Crit, r.Imp, r.AtHead)
			}
			if w.PRIssue == workerwatch.PRIssueGH {
				pr += " (stale: " + w.PRNote + ")"
			}
		} else if w.PRNote != "" {
			pr = w.PRNote
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\treports: %s\tpr: %s\n",
			termsafe.SafeLineMax(w.Name, 64), orDash(w.Address), status, orDash(w.Model),
			termsafe.SafeLineMax(w.Reports.String(), 200), termsafe.SafeLineMax(pr, 200))
	}
	for _, n := range snap.Notes {
		fmt.Fprintf(&b, "note: %s\n", termsafe.SafeLineMax(n, 300))
	}
	if snap.HCUnavailable != "" {
		fmt.Fprintf(&b, "note: %s\n", termsafe.SafeLineMax(snap.HCUnavailable, 300))
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return termsafe.SafeLineMax(s, 64)
}

// streamWatchEvents runs the reactive NDJSON event loop for `--stream`.
// It collects one baseline snapshot (emitting watch.hc_unavailable right away
// if hc is unreachable), then waits on hc.Events plus a fallback poll ticker,
// writing one compact JSON line per transition until ctx is cancelled.
func streamWatchEvents(ctx context.Context, out io.Writer, c *workerwatch.Collector, hc workerwatch.CLI, interval time.Duration) error {
	streamCtx, cancel := context.WithCancel(ctx)
	ev := hc.Events(streamCtx)
	defer func() {
		cancel()
		<-ev.Done
	}()

	enc := termsafe.JSONEncoder(out)

	prev := c.Collect(streamCtx, false)
	if prev.HCUnavailable != "" {
		if err := enc.Encode(workerwatch.StreamEvent{
			Time:   prev.Taken,
			Type:   workerwatch.EventHCUnavailable,
			Reason: prev.HCUnavailable,
		}); err != nil {
			return err
		}
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	wake := ev.Wake
	for {
		select {
		case <-streamCtx.Done():
			return nil
		case _, ok := <-wake:
			if !ok {
				// Event stream closed; keep running on the fallback poll ticker.
				wake = nil
				continue
			}
		case <-ticker.C:
		}
		if streamCtx.Err() != nil {
			return nil
		}
		next, err := streamWatchStep(enc.Encode, prev, c.Collect(streamCtx, false))
		if err != nil {
			return err
		}
		prev = next
	}
}

// streamWatchStep writes the events between prev and cur and returns the
// baseline for the next tick. A part of a worker that cur could not read keeps
// its last good read, so an errored tick never becomes the baseline (#1714).
func streamWatchStep(encode func(any) error, prev, cur workerwatch.Snapshot) (workerwatch.Snapshot, error) {
	for _, event := range workerwatch.Diff(prev, cur) {
		if err := encode(event); err != nil {
			return prev, err
		}
	}
	return workerwatch.Baseline(prev, cur), nil
}
