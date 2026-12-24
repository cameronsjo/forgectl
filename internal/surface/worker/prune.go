package worker

import (
	"fmt"
	"time"
)

// This file decides which old ledger rows and status cache entries `surface
// prune` removes: closed rows whose worktree and terminal are gone, and cache
// entries, older than a cutoff. A row stays when either cannot be checked.
// Prune never removes a worktree.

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
	// WorktreeHeld says what still holds the worktree at path for the row
	// name of the ledger id, and what to do about it; "" means it is proven
	// gone, and an error means it cannot say. It is asked only for a closed
	// row older than the cutoff.
	WorktreeHeld func(id LedgerID, name, path string) (string, error)
	// TerminalGone reports whether nothing runs in the row's terminal any
	// more, with the reason either way; false means it runs, or nothing could
	// say. It is asked last, only for a row everything else would remove.
	TerminalGone func(LedgerID, Row) (gone bool, why string)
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
// in.WorktreeHeld and in.TerminalGone.
func PlanPrune(in PruneInput) PrunePlan {
	var p PrunePlan
	cutoff := in.Now.Add(-in.OlderThan)
	for _, l := range in.Ledgers {
		if l.Err != "" {
			p.Notes = append(p.Notes, fmt.Sprintf("the ledger for %s (session %s) could not be read, so none of its rows is removed: %s", l.ID.Repo, l.ID.Session, l.Err))
		}
	}

	for _, l := range in.Ledgers {
		for _, r := range l.Rows {
			it := PruneItem{Kind: PruneKindLedger, Name: r.Name, Repo: l.ID.Repo, Session: l.ID.Session, State: string(r.Stage), At: r.StartedAt, ledgerRow: r, ledgerID: l.ID}
			if r.ClosedAt != nil {
				it.At = *r.ClosedAt
			}
			var remove bool
			if remove, it.Reason = in.ledgerRowGoes(l.ID, r, it.At, cutoff); remove {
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

// ledgerRowGoes decides one row of the ledger id, dated at, and says why.
func (in PruneInput) ledgerRowGoes(id LedgerID, r Row, at, cutoff time.Time) (bool, string) {
	atText, cutoffText := at.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339)
	why := fmt.Sprintf("closed %s, older than the cutoff", atText)
	switch {
	case r.Stage != StageClosed:
		return false, fmt.Sprintf("stage %s is not pruned (only closed rows are)", r.Stage)
	case !at.Before(cutoff) && r.ClosedAt == nil:
		return false, fmt.Sprintf("started %s and has no closed_at, not older than the cutoff %s", atText, cutoffText)
	case !at.Before(cutoff):
		return false, fmt.Sprintf("closed %s, not older than the cutoff %s", atText, cutoffText)
	}
	// The row is the only record of a worktree its close kept, so it stays
	// until that worktree is proven gone.
	if keep := in.keptWorktreeReason(id, r); keep != "" {
		return false, keep
	}
	if r.ClosedAt == nil {
		why = fmt.Sprintf("closed with no closed_at, started %s, and its worktree no longer exists", atText)
	}
	if in.TerminalGone == nil {
		return false, "closed, and its terminal cannot be checked"
	}
	gone, terminal := in.TerminalGone(id, r)
	if !gone {
		return false, terminal
	}
	return true, why + "; " + terminal
}

// keptWorktreeReason returns why the closed row r of the ledger id must
// stay because its worktree is not proven gone, or "" when it is. A row that
// recorded no worktree path is judged by the path forgectl would have used for
// its name (WorktreePath). A read-only row has no worktree to keep it.
func (in PruneInput) keptWorktreeReason(id LedgerID, r Row) string {
	if r.ReadOnly {
		return "" // it never had one, and one under its name is not its own
	}
	what, path, unrecorded := "its kept worktree", r.Worktree, ""
	if r.ClosedAt == nil {
		what = "its worktree"
	}
	if path == "" {
		what, path, unrecorded = "the worktree for its name", WorktreePath(id.Repo, r.Name), " (no path was recorded)"
	}
	lead := "closed"
	if r.ClosedAt == nil {
		lead = "closed with no closed_at"
	}
	subject := fmt.Sprintf("%s, and %s %s%s", lead, what, path, unrecorded)
	if in.WorktreeHeld == nil {
		return subject + " cannot be checked"
	}
	held, err := in.WorktreeHeld(id, r.Name, path)
	switch {
	case err != nil:
		return fmt.Sprintf("%s cannot be checked: %v", subject, err)
	case held != "":
		return subject + " " + held
	}
	return ""
}
