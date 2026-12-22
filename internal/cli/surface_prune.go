package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface prune` removes old closed ledger rows and leftover status cache
// entries.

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
	// worktreeGone reports whether a closed ledger row's recorded worktree
	// path no longer exists (worker.PruneInput.WorktreeGone).
	worktreeGone func(path string) (bool, error)
}

// pruneCache is the slice of worker.StatusCache prune uses.
type pruneCache interface {
	Entries() ([]worker.StatusCacheEntry, error)
	Remove(worker.StatusCacheEntry) error
}

func newSurfacePruneCmd(_ module.Deps) *cobra.Command {
	var (
		olderThan string
		dryRun    bool
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove old closed ledger rows and status cache entries",
		Long: `prune removes ledger rows at stage closed whose closed_at is older than
--older-than (default 30d) and whose recorded worktree is gone, from every
ledger in the state directory, and surface status cache entries older builds
left there, last written before the cutoff. A closed ledger row from before
closed_at existed goes only when its started_at is older than the cutoff and
its recorded worktree path no longer exists.

--dry-run reads everything and writes nothing. --json prints {"dry_run",
"older_than","cutoff","removed":[...],"kept":[...],"notes"}, each row
{"kind","name","repo","session","state","at","reason"}; kind is ledger or
status-cache (named by head), and with --dry-run removed is what would be
removed.

Exit 0: pruned (or previewed). Exit 1: the state could not be read or
written (the status cache or the ledger directory). Exit 2: a usage error only, such as --older-than under 1h.

  forgectl surface prune --dry-run
  forgectl surface prune --older-than 14d --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			age, err := pr.ParseRetention(olderThan)
			if err != nil {
				return WithExitCode(fmt.Errorf("--older-than: %w", err), exitUsage)
			}
			d, err := realPruneDeps()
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
func realPruneDeps() (pruneDeps, error) {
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
		worktreeGone: pathGone,
	}, nil
}

// pathGone reports whether path no longer exists, without following a
// final symlink. Any error other than "does not exist" means it cannot say.
func pathGone(path string) (bool, error) {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	}
	return false, err
}

// runPrune reads every ledger, decides with worker.PlanPrune, and, unless
// dryRun, removes the ledger rows and cache entries, each only if it is still
// as read. An error means the ledger directory could not be read.
func runPrune(_ context.Context, d pruneDeps, now time.Time, olderThan time.Duration, dryRun bool) (pruneResult, error) {
	res := pruneResult{DryRun: dryRun, Cutoff: now.Add(-olderThan).UTC(), Removed: []worker.PruneItem{}, Kept: []worker.PruneItem{}, Notes: []string{}}
	ids, bad, err := d.ledgers()
	if err != nil {
		return res, fmt.Errorf("list the ledgers: %w", err)
	}
	for _, name := range bad {
		res.Notes = append(res.Notes, "skipped a ledger file that could not be read: "+name)
	}
	in := worker.PruneInput{Now: now, OlderThan: olderThan, WorktreeGone: d.worktreeGone,
		HerdrErr: errLegacyBackend.Error()}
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
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "note: %s\n", termsafe.SafeLineMax(n, 300))
	}
	_, err := io.WriteString(out, b.String())
	return err
}
