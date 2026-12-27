package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface prune` removes old closed ledger rows and leftover status cache
// entries.

// maxPruneReasonLen bounds a kept row's printed reason, which may hold a
// worktree path, an hc error and a command to run.
const maxPruneReasonLen = 1200

// pruneTimeout bounds one `surface prune`.
const pruneTimeout = 2 * time.Minute

// pruneResult is what `surface prune --json` prints. Additive changes only
// (ADR-0008 rule 2).
type pruneResult struct {
	DryRun    bool      `json:"dry_run"`
	OlderThan string    `json:"older_than"`
	Cutoff    time.Time `json:"cutoff"`
	// Removed is what was removed, or with --dry-run what would be.
	Removed []worker.PruneItem `json:"removed"`
	Kept    []worker.PruneItem `json:"kept"`
	Notes   []string           `json:"notes"`
}

// pruneLedger is the slice of *worker.Ledger prune uses.
type pruneLedger interface {
	Rows() ([]worker.Row, error)
	RemoveIf(name string, match func(worker.Row) bool) error
}

// pruneDeps are prune's seams.
type pruneDeps struct {
	ledgers func() ([]worker.LedgerID, []string, error)
	ledger  func(worker.LedgerID) (pruneLedger, error)
	// cache is the status cache; nil prunes none.
	cache pruneCache
	// worktreeHeld says what still holds a closed row's worktree
	// (worker.PruneInput.WorktreeHeld).
	worktreeHeld func(ctx context.Context, id worker.LedgerID, name, path string) (string, error)
	// session is the ledger session this environment's surface verbs open.
	session string
	// hc opens the hc adapter. It is called only when a row needs hc's
	// answer, so a prune with nothing to ask runs without hc.
	hc func() (pruneHc, error)
}

// pruneHc is the slice of *hcadapter.Adapter prune asks. Both read only.
type pruneHc interface {
	Abandoned(ctx context.Context, ref backend.Ref, launched string, legacy bool) (string, error)
	Probe(ctx context.Context, ref backend.Ref) backend.ProbeResult
}

// pruneCache is the slice of worker.StatusCache prune uses.
type pruneCache interface {
	Entries() ([]worker.StatusCacheEntry, error)
	Remove(worker.StatusCacheEntry) error
}

func newSurfacePruneCmd(deps module.Deps) *cobra.Command {
	var (
		olderThan string
		dryRun    bool
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove old closed ledger rows and status cache entries",
		Long: `prune removes ledger rows at stage closed whose closed_at is older than
--older-than (default 30d), whose worktree is proven gone and whose terminal
is gone too, from every ledger in the state directory. It also removes surface
status cache entries that older builds left there, last written before the
cutoff. A closed ledger row from before closed_at existed ages by its
started_at. prune never removes a worktree.

A worktree is proven gone when the ledger's repository directory exists,
nothing is at the worktree's path and git no longer lists it. A row that
recorded no path is judged by the path forgectl uses for its name. Otherwise
the row stays, with the reason.

hc is asked about the terminal, and only for a row that would go otherwise. As
with surface list, asking starts an hc core when none runs. The row goes when
hc has no such terminal any more or says it finished. It stays, with the
reason, when the terminal still runs or hc does not answer (hc is not on PATH,
its core cannot be read, or HC_SESSION or the environment picks another core
than the one the worker ran on). A row whose terminal was in a host forgectl no
longer supports (tmux, herdr, cmux, rex) goes without asking. A row that
recorded no terminal goes only when its launch recorded a failure; one whose
launch never finished stays. surface forget <name> --repo <repo> drops a
closed row by hand.

--dry-run reads everything and writes nothing. --json prints {"dry_run",
"older_than","cutoff","removed":[...],"kept":[...],"notes"}, each row
{"kind","name","repo","session","state","at","reason"}; kind is ledger or
status-cache (named by head), and with --dry-run removed is what would be
removed.

Exit 0: pruned (or previewed). Exit 1: the state could not be read or
written (the status cache or the ledger directory). Exit 2: a usage error
only, such as --older-than under 1h.

  forgectl surface prune --dry-run
  forgectl surface prune --older-than 14d --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			age, err := pr.ParseRetention(olderThan)
			if err != nil {
				return WithExitCode(fmt.Errorf("--older-than: %w", err), exitUsage)
			}
			d, err := realPruneDeps(deps.Runner)
			if err != nil {
				// The state could not be opened: the verb ran and failed (ADR-0015
				// exit 1), not a call to fix.
				return WithExitCode(termsafe.Error(err), exitFailed)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), pruneTimeout)
			defer cancel()
			res, err := runPrune(ctx, d, time.Now(), age, dryRun)
			if err != nil {
				return WithExitCode(termsafe.Error(err), exitFailed)
			}
			res.OlderThan = olderThan
			return reportPrune(cmd.OutOrStdout(), res, asJSON)
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "30d", "remove rows older than this (30d, 720h; at least 1h)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would be removed and write nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"dry_run","older_than","cutoff","removed","kept","notes"} as JSON`)
	return cmd
}

// realPruneDeps wires prune to the machine's ledgers and status cache.
func realPruneDeps(run worker.GitRunner) (pruneDeps, error) {
	cache, err := worker.OpenStatusCache()
	if err != nil {
		return pruneDeps{}, err
	}
	return pruneDeps{
		ledgers: worker.ListLedgers,
		ledger: func(id worker.LedgerID) (pruneLedger, error) {
			return worker.Open(id.Repo, id.Session)
		},
		cache:        cache,
		worktreeHeld: worktreeHeld(run, hcadapter.LedgerSession(os.Getenv)),
		session:      hcadapter.LedgerSession(os.Getenv),
		hc:           openPruneHc,
	}, nil
}

// worktreeHeld answers worker.PruneInput.WorktreeHeld with the read surface
// forget uses (readWorktreePresence), and names the step that clears each case.
// A missing repository directory, as on an unmounted drive, proves nothing
// about a worktree under or beside it. session is the ledger session this
// environment's surface verbs open.
func worktreeHeld(run worker.GitRunner, session string) func(context.Context, worker.LedgerID, string, string) (string, error) {
	type repoWorktrees struct {
		listed map[string]bool
		err    error
	}
	var mu sync.Mutex
	byRepo := make(map[string]repoWorktrees)
	listedFor := func(ctx context.Context, repo string) (map[string]bool, error) {
		mu.Lock()
		if cached, ok := byRepo[repo]; ok {
			mu.Unlock()
			return cached.listed, cached.err
		}
		mu.Unlock()

		var entry repoWorktrees
		if _, err := os.Stat(repo); errors.Is(err, os.ErrNotExist) {
			entry.err = fmt.Errorf("the ledger's repository directory is missing, so the row stays until the repository is back at that path: %w", err)
		} else if err != nil {
			entry.err = fmt.Errorf("the ledger's repository directory: %w", err)
		} else {
			entry.listed, entry.err = worker.ListedWorktrees(ctx, run, repo)
		}

		mu.Lock()
		byRepo[repo] = entry
		mu.Unlock()
		return entry.listed, entry.err
	}

	return func(ctx context.Context, id worker.LedgerID, name, path string) (string, error) {
		listedMap, err := listedFor(ctx, id.Repo)
		if err != nil {
			return "", err
		}
		var onDisk bool
		if _, lerr := os.Lstat(path); lerr == nil {
			onDisk = true
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", fmt.Errorf("check %s: %w", path, lerr)
		}
		listed := listedMap[path]
		git := "git -C " + termsafe.QuotePath(id.Repo) + " worktree "
		const again = ", then forgectl surface prune again"
		switch {
		case onDisk && !listed:
			return "exists but git does not list it as a worktree; look in " + termsafe.QuotePath(path) + " and remove it by hand", nil
		case onDisk:
			command, note, ok := surfaceCommand(id, "close", name, session)
			if !ok {
				return "still exists; " + note + "; save its work, ignored files included, then run " + git + "remove " + termsafe.QuotePath(path) + again, nil
			}
			return "still exists; run " + command + " once its work is saved" + note, nil
		case listed:
			return "is gone from disk but git still lists it; run " + git + "remove " + termsafe.QuotePath(path) + again, nil
		}
		return "", nil
	}
}

// openPruneHc opens the hc adapter for this environment's core.
func openPruneHc() (pruneHc, error) {
	a, err := newHcClient()
	if err != nil {
		return nil, err
	}
	return a, nil
}

// terminalGone answers worker.PruneInput.TerminalGone: whether the terminal a
// closed row recorded is gone or finished. A host other than hc is one
// forgectl no longer drives, so nothing can be asked and the row is history.
// Anything short of an answer from hc keeps the row. A row with no recorded
// terminal goes only when its launch recorded a failure: close overwrites the
// stage, and a launch killed partway may have left a terminal running. session
// is the ledger session this environment's surface verbs open.
func terminalGone(ctx context.Context, open func() (pruneHc, error), session string) func(worker.LedgerID, worker.Row) (bool, string) {
	type opened struct {
		hc  pruneHc
		err error
	}
	hcOnce := sync.OnceValue(func() opened {
		hc, err := open()
		return opened{hc, err}
	})
	noAnswer := func(err error) string {
		return "hc did not answer whether its terminal is gone, so the row stays: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
	}
	return func(id worker.LedgerID, r worker.Row) (bool, string) {
		byHand := forgetHint(id, r.Name, session)
		unanswered := func(err error) (bool, string) {
			return false, noAnswer(err) + "; " + byHand
		}
		if len(r.Ref) == 0 {
			if r.Recovery != "" {
				return false, "no terminal was recorded, and a failed launch may have left one labeled " + r.Recovery
			}
			if r.Failure == "" {
				return false, "no terminal was recorded and its launch never finished, so one may still be running; " + byHand
			}
			return true, "no terminal was recorded, and its launch failed"
		}
		ref, err := backend.DecodeRef(r.Ref)
		if err != nil {
			return false, "the ledger reference does not decode, so its terminal cannot be checked"
		}
		if ref.Kind() != backend.KindHc {
			return true, "its terminal was in " + ref.Kind().String() + ", which forgectl no longer supports"
		}
		o := hcOnce()
		if o.err != nil {
			// surface forget needs hc too, so it is no way out here.
			return false, noAnswer(o.err)
		}
		// Abandoned first: an address hc handed out again reads as another
		// worker's to Probe, and is proof of a gone terminal to Abandoned.
		reason, err := o.hc.Abandoned(ctx, ref, r.HcSelection, false)
		switch {
		case err == nil:
			return true, reason
		case errors.Is(err, hcadapter.ErrSelectionUnproven):
			return unanswered(errors.New("this environment reaches a different hc core than the one the worker ran on"))
		case !errors.Is(err, hcadapter.ErrStillThere):
			return unanswered(err)
		}
		stillThere := err
		res := o.hc.Probe(ctx, ref)
		switch res.State() {
		case backend.ProbeIdentityMismatch:
			return false, "hc answered, but the terminal at its recorded address is not this row's, so the row stays: " +
				termsafe.SafeLineMax(stillThere.Error(), maxLedgerFailureLen) + "; " + byHand
		case backend.ProbeGone:
			return true, "hc says its terminal finished"
		case backend.ProbePresent:
			return false, "hc says its terminal is still running"
		default:
			return unanswered(errors.New(causeText(res)))
		}
	}
}

// surfaceCommand is `forgectl surface <verb>` for the row name of the ledger
// id, complete from any directory. session is the one this environment opens;
// a row in another needs HC_SESSION, and note says so. ok is false when the
// verb cannot open the ledger at all, and note then says that instead.
func surfaceCommand(id worker.LedgerID, verb, name, session string) (command, note string, ok bool) {
	other, isHc := strings.CutPrefix(id.Session, hcadapter.LedgerPrefix)
	if !isHc {
		return "", "surface " + verb + " cannot open the ledger of session " + id.Session, false
	}
	command = "forgectl surface " + verb + " " + name + " --repo " + termsafe.QuotePath(id.Repo)
	if id.Session != session {
		command, note = "HC_SESSION="+other+" "+command, " (the row is in session "+id.Session+")"
	}
	return command, note, true
}

// forgetHint names the command that drops the row name of the ledger id by
// hand.
func forgetHint(id worker.LedgerID, name, session string) string {
	command, note, ok := surfaceCommand(id, "forget", name, session)
	if !ok {
		return note
	}
	return command + " drops it by hand" + note
}

// runPrune reads every ledger, decides with worker.PlanPrune, and, unless
// dryRun, removes the ledger rows and cache entries, each only if it is still
// as read. An error means the ledger directory could not be read.
func runPrune(ctx context.Context, d pruneDeps, now time.Time, olderThan time.Duration, dryRun bool) (pruneResult, error) {
	res := pruneResult{DryRun: dryRun, Cutoff: now.Add(-olderThan).UTC(), Removed: []worker.PruneItem{}, Kept: []worker.PruneItem{}, Notes: []string{}}
	ids, bad, err := d.ledgers()
	if err != nil {
		return res, fmt.Errorf("list the ledgers: %w", err)
	}
	for _, name := range bad {
		res.Notes = append(res.Notes, "skipped a ledger file that could not be read: "+name)
	}
	in := worker.PruneInput{Now: now, OlderThan: olderThan,
		WorktreeHeld: func(id worker.LedgerID, name, path string) (string, error) {
			return d.worktreeHeld(ctx, id, name, path)
		},
		TerminalGone: terminalGone(ctx, d.hc, d.session)}
	stores := map[worker.LedgerID]pruneLedger{}
	for _, id := range ids {
		pl := worker.PruneLedger{ID: id}
		led, err := d.ledger(id)
		if err == nil {
			pl.Rows, err = led.Rows()
		}
		if err != nil {
			pl.Err = termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
		} else {
			stores[id] = led
		}
		in.Ledgers = append(in.Ledgers, pl)
	}
	if d.cache != nil {
		if in.Cache, err = d.cache.Entries(); err != nil {
			res.Notes = append(res.Notes, "the status cache could not be listed: "+termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen))
		}
	}
	plan := worker.PlanPrune(in)
	res.Kept = append(res.Kept, plan.Keep...)
	res.Notes = append(res.Notes, plan.Notes...)

	if dryRun {
		res.Removed = append(res.Removed, plan.Remove...)
		return res, nil
	}
	var ledgerItems, cacheItems []worker.PruneItem
	for _, it := range plan.Remove {
		if it.Kind == worker.PruneKindLedger {
			ledgerItems = append(ledgerItems, it)
		} else {
			cacheItems = append(cacheItems, it)
		}
	}
	for _, it := range ledgerItems {
		id, row := it.LedgerRow()
		err := stores[id].RemoveIf(row.Name, worker.SameRow(row))
		switch {
		case err == nil:
			res.Removed = append(res.Removed, it)
		case errors.Is(err, worker.ErrRowChanged), errors.Is(err, worker.ErrNoRow):
			it.Reason = "the row changed since prune read it"
			res.Kept = append(res.Kept, it)
		default:
			it.Reason = "the ledger could not be written: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
			res.Kept = append(res.Kept, it)
		}
	}
	for _, it := range cacheItems {
		if err := d.cache.Remove(it.CacheEntry()); err != nil {
			it.Reason = "not removed: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
			res.Kept = append(res.Kept, it)
			continue
		}
		res.Removed = append(res.Removed, it)
	}
	return res, nil
}

func reportPrune(out io.Writer, r pruneResult, asJSON bool) error {
	if asJSON {
		return writeJSON(out, r)
	}
	verb := "removed"
	if r.DryRun {
		verb = "would remove"
	}
	var b strings.Builder
	count := map[string]int{}
	for _, it := range r.Removed {
		count[it.Kind]++
	}
	fmt.Fprintf(&b, "%s %d ledger rows and %d status cache entries older than %s\n", verb,
		count[worker.PruneKindLedger], count[worker.PruneKindCache], r.Cutoff.Format(time.RFC3339))
	for _, it := range r.Removed {
		fmt.Fprintf(&b, "  %s %s %s (%s)\n", it.Kind, termsafe.SafeLineMax(it.Name, 64), termsafe.SafeLineMax(it.State, 16), safeColumnPath(it.Repo))
	}
	for _, it := range r.Kept {
		if it.Kind == worker.PruneKindCache || it.State == string(worker.StageClosed) {
			fmt.Fprintf(&b, "  kept %s: %s\n", termsafe.SafeLineMax(it.Name, 64), termsafe.SafeLineMax(it.Reason, maxPruneReasonLen))
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "note: %s\n", termsafe.SafeLineMax(n, 300))
	}
	_, err := io.WriteString(out, b.String())
	return err
}
