package worker

import (
	"fmt"
	"time"
)

// This file decides which old ledger rows and status cache entries `surface
// prune` removes: closed rows whose worktree and terminal are gone, and cache
// entries, older than a cutoff. A row stays when either cannot be checked.

// PruneLedger is one ledger as prune read it.
type PruneLedger struct {
	ID   LedgerID
	Rows []Row
	// Err says why the ledger could not be read; its rows are then unknown.
	Err string
}

// PruneInput is everything a prune decision reads.
type PruneInput struct {
	Now       time.Time
	OlderThan time.Duration
	Ledgers   []PruneLedger
	// Cache is the status cache's entries. One older than the cutoff goes:
	// an entry serves only the head it names, and rows do not record heads.
	Cache []StatusCacheEntry
	// WorktreeGone reports whether a closed ledger row's recorded worktree
	// path no longer exists; an error means it cannot say. It is asked only
	// for a closed row older than the cutoff.
	WorktreeGone func(path string) (bool, error)
	// TerminalGone reports whether nothing runs in the row's terminal any
	// more, with the reason either way; false means it runs, or nothing could
	// say. It is asked last, only for a row everything else would remove.
	TerminalGone func(Row) (gone bool, why string)
}

// Prune item kinds.
const (
	PruneKindLedger = "ledger"
	PruneKindCache  = "status-cache"
)

// PruneItem is one row prune removes or keeps, with the reason.
type PruneItem struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Repo    string `json:"repo"`
	Session string `json:"session,omitempty"`
	// State is the ledger stage, or "cached".
	State string `json:"state"`
	// At is the ledger row's closed_at (started_at for a row closed before
	// closed_at was recorded), or when the cache entry was written.
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`

	ledgerRow Row
	ledgerID  LedgerID
	cache     StatusCacheEntry
}

// LedgerRow is the ledger row a ledger item names, and its ledger.
func (it PruneItem) LedgerRow() (LedgerID, Row) { return it.ledgerID, it.ledgerRow }

// CacheEntry is the status cache entry a cache item names.
func (it PruneItem) CacheEntry() StatusCacheEntry { return it.cache }

// PrunePlan is what a prune removes and keeps.
type PrunePlan struct {
	Remove []PruneItem
	Keep   []PruneItem
	// Notes say what was skipped wholesale: a ledger that could not be read.
	Notes []string
}

// PlanPrune decides what to remove. It is pure but for
// in.WorktreeGone and in.TerminalGone.
func PlanPrune(in PruneInput) PrunePlan {
	var p PrunePlan
	cutoff := in.Now.Add(-in.OlderThan)
	for _, l := range in.Ledgers {
		if l.Err != "" {
			p.Notes = append(p.Notes, fmt.Sprintf("the ledger for %s (herdr session %s) could not be read, so none of its rows is removed: %s", l.ID.Repo, l.ID.Session, l.Err))
		}
	}

	for _, l := range in.Ledgers {
		for _, r := range l.Rows {
			it := PruneItem{Kind: PruneKindLedger, Name: r.Name, Repo: l.ID.Repo, Session: l.ID.Session, State: string(r.Stage), At: r.StartedAt, ledgerRow: r, ledgerID: l.ID}
			if r.ClosedAt != nil {
				it.At = *r.ClosedAt
			}
			var remove bool
			if remove, it.Reason = in.ledgerRowGoes(r, it.At, cutoff); remove {
				p.Remove = append(p.Remove, it)
			} else {
				p.Keep = append(p.Keep, it)
			}
		}
	}

	for _, e := range in.Cache {
		if e.ModTime.Before(cutoff) {
			p.Remove = append(p.Remove, PruneItem{Kind: PruneKindCache, Name: e.Head, State: "cached", At: e.ModTime,
				Reason: "written " + e.ModTime.UTC().Format(time.RFC3339) + ", older than the cutoff", cache: e})
		}
	}
	return p
}

// ledgerRowGoes decides one ledger row dated at, and says why.
func (in PruneInput) ledgerRowGoes(r Row, at, cutoff time.Time) (bool, string) {
	atText, cutoffText := at.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339)
	why := fmt.Sprintf("closed %s, older than the cutoff", atText)
	switch {
	case r.Stage != StageClosed:
		return false, fmt.Sprintf("stage %s is not pruned (only closed rows are)", r.Stage)
	case !at.Before(cutoff) && r.ClosedAt == nil:
		return false, fmt.Sprintf("started %s and has no closed_at, not older than the cutoff %s", atText, cutoffText)
	case !at.Before(cutoff):
		return false, fmt.Sprintf("closed %s, not older than the cutoff %s", atText, cutoffText)
	case r.ClosedAt != nil:
		// The row is the only record of a worktree its close kept, so it
		// stays while that worktree exists.
		if keep := keptWorktreeReason(r, in.WorktreeGone); keep != "" {
			return false, keep
		}
	default:
		// Closed before closed_at was recorded: the close time is unknown,
		// and the row is the only record of the worktree it kept, so it goes
		// only once that worktree is gone.
		if keep := closedWithoutTimeReason(r, in.WorktreeGone); keep != "" {
			return false, keep
		}
		why = fmt.Sprintf("closed with no closed_at, started %s, and its worktree %s no longer exists", atText, r.Worktree)
	}
	if in.TerminalGone == nil {
		return false, "closed, and its terminal cannot be checked"
	}
	gone, terminal := in.TerminalGone(r)
	if !gone {
		return false, terminal
	}
	return true, why + "; " + terminal
}

// closedWithoutTimeReason returns why a closed ledger row with no closed_at
// must stay, or "" when its recorded worktree is gone.
func closedWithoutTimeReason(r Row, gone func(string) (bool, error)) string {
	if r.Worktree == "" {
		return fmt.Sprintf("closed with no closed_at and no recorded worktree path, so prune cannot tell its worktree is gone; run surface close %s", r.Name)
	}
	if gone == nil {
		return "closed with no closed_at, and its worktree cannot be checked"
	}
	ok, err := gone(r.Worktree)
	switch {
	case err != nil:
		return fmt.Sprintf("closed with no closed_at, and its worktree %s cannot be checked: %v", r.Worktree, err)
	case !ok:
		return fmt.Sprintf("closed with no closed_at, and its worktree %s still exists; run surface close %s once its work is saved", r.Worktree, r.Name)
	}
	return ""
}

// keptWorktreeReason returns why a closed ledger row with a closed_at must
// stay because its recorded worktree may still exist, or "" when it records
// no worktree or the worktree is gone.
func keptWorktreeReason(r Row, gone func(string) (bool, error)) string {
	if r.Worktree == "" {
		return ""
	}
	if gone == nil {
		return fmt.Sprintf("closed, and its worktree %s cannot be checked", r.Worktree)
	}
	ok, err := gone(r.Worktree)
	switch {
	case err != nil:
		return fmt.Sprintf("closed, and its worktree %s cannot be checked: %v", r.Worktree, err)
	case !ok:
		return fmt.Sprintf("closed, and its kept worktree %s still exists; run surface close %s once its work is saved", r.Worktree, r.Name)
	}
	return ""
}
