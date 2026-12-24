package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/cameronsjo/forgectl/internal/ghfail"
)

// Source enumerates open work items from one tracker host. Items returns the
// rows, per-query degradation notes, and a fatal error only when the source
// produced nothing usable at all. This interface is the multi-host seam: the
// GitHub source ships now, a Gitea source implements the same contract later.
type Source interface {
	Name() string
	Items(ctx context.Context) ([]Item, []string, error)
}

// sourceResult carries one source's outcome out of the Aggregate fan-out,
// in that source's indexed slot.
type sourceResult struct {
	name  string
	items []Item
	notes []string
	err   error
}

// Aggregate fans the sources out concurrently and merges their items: deduped
// by Key (sources own disjoint hosts, so a collision is a same-item re-read
// and last-write-wins is safe), sorted deterministically. A failed source
// degrades to a note; Aggregate errors only when EVERY source failed —
// all-degraded means there is no data to render, and rendering an empty
// dashboard as though the inventory were clear would be a lie.
func Aggregate(ctx context.Context, sources ...Source) ([]Item, []string, error) {
	if len(sources) == 0 {
		return nil, nil, fmt.Errorf("review: no sources configured")
	}

	// Each source writes its own indexed slot, and the slots are read in
	// source order, so the notes come out in the same order on every run
	// rather than in arrival order (#1018).
	results := make([]sourceResult, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, notes, err := src.Items(ctx)
			results[i] = sourceResult{src.Name(), items, notes, err}
		}()
	}
	wg.Wait()

	var (
		notes       []string
		failures    []error
		sawDeadline bool
		sawCanceled bool
	)
	byKey := make(map[string]Item)
	for _, res := range results {
		notes = append(notes, res.notes...)
		if res.err != nil {
			// The source error is LOGGED but never rendered or returned: a
			// source's error can wrap subprocess stderr verbatim, and both the
			// note and the aggregate error reach a terminal. Only the two
			// standard context sentinels survive, as identity — the specific
			// reason lives in the log and in the source's own notes.
			slog.Warn("Review source degraded.", "source", res.name, "error", res.err)
			// The categorical "source failed" note only when the source gave
			// none of its own: its per-query notes already say what failed
			// and why, and a bare "github: source failed" after them adds
			// nothing (forgectl#1096).
			if len(res.notes) == 0 {
				notes = append(notes, fmt.Sprintf("%s: source failed", res.name))
			}
			failures = append(failures, res.err)
			sawDeadline = sawDeadline || errors.Is(res.err, context.DeadlineExceeded)
			sawCanceled = sawCanceled || errors.Is(res.err, context.Canceled)
			continue
		}
		for _, it := range res.items {
			byKey[it.Key()] = it
		}
	}
	failed := len(failures)
	if failed == len(sources) {
		// The shared category is fixed text, so it survives where the source
		// errors do not.
		return nil, notes, ghfail.WithCause(safeAggregateError(errors.New("review: every source failed"), sawDeadline, sawCanceled), ghfail.Shared(failures...))
	}

	out := make([]Item, 0, len(byKey))
	for _, it := range byKey {
		out = append(out, it)
	}
	SortItems(out)
	slog.Info("Successfully aggregated review inventory.", "items", len(out), "sources", len(sources), "degraded_sources", failed, "notes", len(notes))
	return out, notes, nil
}
