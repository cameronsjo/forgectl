package pr

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/ghfail"
)

// PR is one open pull request surfaced by the discovery layer — the rich type
// Phase 1 never fetched (its core only resolves head ref/oid/repo). UpdatedAt
// is the PR's latest activity timestamp (gh's updatedAt — bumped by a push,
// comment, label, or review, not commits alone): the reviewed store compares
// its mark against it, so any newer activity auto-un-dims the row.
type PR struct {
	Ref       Ref
	Title     string
	Author    string
	State     string
	IsDraft   bool
	Labels    []string
	UpdatedAt time.Time
	URL       string
}

// Dashboard is the sectioned view `pr dash` renders: the local in-flight
// reviews (breadcrumbs, no gh), the PRs whose review is requested of you, and
// your own open PRs.
type Dashboard struct {
	// ActiveReviews carries presentation rows, not actionable sessions: the
	// dashboard must show a review whose workspace has been deleted so the
	// leftover breadcrumb is discoverable and tearable down.
	ActiveReviews []SessionSummary
	AwaitingYou   []PR
	YourOpen      []PR

	// AwaitingYouFresh and YourOpenFresh say how old each gh section is, and
	// why its last fetch failed when it did.
	AwaitingYouFresh ghcache.Freshness
	YourOpenFresh    ghcache.Freshness
}

// prSearchFields is the --json field set every `gh search prs` query requests.
// repository is fetched for nameWithOwner → Ref; updatedAt drives the un-dim;
// labels ride for the review surface (pr prs/dash simply ignore them).
const prSearchFields = "number,title,url,author,updatedAt,isDraft,state,repository,labels"

// prepareConcurrency bounds the total number of in-flight git checkouts across
// a PrepareMany fan-out, so a large multiselect doesn't spawn one git process
// per PR at once. Same-repo PRs are additionally serialized by a keyed mutex.
const prepareConcurrency = 4

// ghSearchPR is the on-the-wire shape of one `gh search prs --json …` row.
type ghSearchPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	UpdatedAt time.Time `json:"updatedAt"`
	IsDraft   bool      `json:"isDraft"`
	State     string    `json:"state"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

// prQueryResult carries one gh-search query's outcome out of the fan-out in
// PRs and Dash: its label (for a degradation note), the parsed rows,
// whether the query hit its --limit (a truncation note, not a failure), and
// any error.
type prQueryResult struct {
	label     string
	prs       []PR
	truncated bool
	fresh     ghcache.Freshness
	err       error
}

// PRs returns the union of open PRs you authored, are assigned, or have been
// asked to review — three `gh search prs` queries fanned out concurrently on
// the Inventory model (one result slot per query, degrade-to-note, results
// read in query order).
// A degraded query contributes a note, not a failure. The result is deduped by
// Ref.String() and sorted deterministically by (slug, number).
func (c *Client) PRs(ctx context.Context) ([]PR, []string, error) {
	prs, notes, _, err := c.PRsWithCause(ctx)
	return prs, notes, err
}

// PRsWithCause is PRs plus the category the degraded queries share
// (ghfail.Shared), for a caller that reports why no query answered. It is
// ghfail.Other when none degraded.
func (c *Client) PRsWithCause(ctx context.Context) ([]PR, []string, ghfail.Cause, error) {
	queries := []struct {
		label string
		flag  string
	}{
		{"authored", "--author"},
		{"assigned", "--assignee"},
		{"review-requested", "--review-requested"},
	}

	// Each query writes only its own slot, and the results are read in
	// query order once all have returned, so the notes come out in the same
	// order on every run whichever query finishes first.
	results := make([]prQueryResult, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Go(func() {
			prs, truncated, err := c.searchPRs(ctx, q.flag)
			results[i] = prQueryResult{label: q.label, prs: prs, truncated: truncated, err: err}
		})
	}
	wg.Wait()

	var notes []string
	var failures []error
	byRef := make(map[string]PR)
	for _, res := range results {
		if res.err != nil {
			// Categorical note, raw cause to the log only. res.err comes off
			// `gh` as an *exec.CommandError whose Error() is that subprocess's
			// stderr verbatim — text the responding host (the configured
			// [github] host, which need not be github.com) or any proxy or gh
			// extension in between chooses. These notes are printed to a terminal, so interpolating
			// %v would hand that writer the operator's screen.
			slog.Warn("PR query degraded.", "query", res.label, "error", res.err)
			notes = append(notes, ghfail.Note(res.label, res.err, c.githubHost))
			failures = append(failures, res.err)
			continue
		}
		if res.truncated {
			notes = append(notes, fmt.Sprintf("%s: results may be truncated at %d", res.label, DefaultSearchLimit))
		}
		for _, p := range res.prs {
			byRef[p.Ref.String()] = p
		}
	}

	out := make([]PR, 0, len(byRef))
	for _, p := range byRef {
		out = append(out, p)
	}
	sortPRs(out)
	slog.Info("Successfully loaded open PRs.", "count", len(out), "degraded_queries", len(notes))
	return out, notes, ghfail.Shared(failures...), nil
}

// Dash builds the sectioned dashboard: local active reviews (c.List, no gh),
// the review-requested-of-you queue, and your own open PRs. The two gh queries
// run concurrently; a degraded query (or an unreadable breadcrumb dir) becomes
// a note rather than failing the whole view. With WithDashCache, a query that
// fails after an earlier success keeps the earlier rows, and its note says how
// old they are.
func (c *Client) Dash(ctx context.Context) (Dashboard, []string, error) {
	return c.dash(ctx, false)
}

// RefreshedDash is Dash that asks GitHub even when the cached rows are fresh.
func (c *Client) RefreshedDash(ctx context.Context) (Dashboard, []string, error) {
	return c.dash(ctx, true)
}

func (c *Client) dash(ctx context.Context, refresh bool) (Dashboard, []string, error) {
	var notes []string

	active, unreadable, err := c.List(ctx)
	if err != nil {
		// Categorical, for the same reason as the query legs below: c.List
		// reads a breadcrumb dir whose path and contents are filesystem
		// material, and the error text carries it verbatim.
		slog.Warn("Active-reviews section degraded.", "error", err)
		notes = append(notes, "active-reviews: listing failed")
	}
	if unreadable > 0 {
		notes = append(notes, fmt.Sprintf("active-reviews: %d record(s) could not be read", unreadable))
	}

	// Same fixed-order fan-out as PRs: awaiting-you's notes always come
	// before your-open's.
	sections := [...]struct{ label, flag string }{
		{"awaiting-you", "--review-requested"},
		{"your-open", "--author"},
	}
	results := make([]prQueryResult, len(sections))
	var wg sync.WaitGroup
	for i, sec := range sections {
		wg.Go(func() {
			prs, truncated, fresh, err := cachedSearchPRs(ctx, c.pin(c.githubHost), c.dashCache, c.githubHost, refresh, SearchOpts{WhoFlag: sec.flag})
			results[i] = prQueryResult{sec.label, prs, truncated, fresh, err}
		})
	}
	wg.Wait()

	dash := Dashboard{ActiveReviews: active}
	for _, res := range results {
		switch res.label {
		case "awaiting-you":
			dash.AwaitingYouFresh = res.fresh
		case "your-open":
			dash.YourOpenFresh = res.fresh
		}
		if res.err != nil {
			// Categorical note, raw cause to the log only — same
			// subprocess-stderr reasoning as PRs above.
			slog.Warn("Dashboard section degraded.", "section", res.label, "error", res.err)
			notes = append(notes, ghfail.Note(res.label, res.err, c.githubHost))
			continue
		}
		if last := res.fresh.LastError; last != nil {
			notes = append(notes, ghfail.StaleNote(res.label, last.Err(), c.githubHost, ghcache.AsOf(res.fresh.FetchedAt, time.Now())))
		}
		if res.truncated {
			notes = append(notes, fmt.Sprintf("%s: results may be truncated at %d", res.label, DefaultSearchLimit))
		}
		sortPRs(res.prs)
		switch res.label {
		case "awaiting-you":
			dash.AwaitingYou = res.prs
		case "your-open":
			dash.YourOpen = res.prs
		}
	}
	slog.Info("Successfully built dashboard.", "active_reviews", len(dash.ActiveReviews), "awaiting_you", len(dash.AwaitingYou), "your_open", len(dash.YourOpen), "degraded_sections", len(notes))
	return dash, notes, nil
}

// searchPRs runs one open-PR search scoped to @me by whoFlag (--author,
// --assignee, or --review-requested) through the shared SearchPRs helper
// (search.go) — the one invocation/parse path this surface shares with
// internal/review's owner-wide fan-out.
//
// It runs pinned to the configured [github] host, because an @me search names
// no repository and so has nothing else to take a host from. Its rows keep an
// empty Ref.Host, which means exactly that host, so viewing, cloning, and
// posting a picked PR stay on the host it was listed from.
func (c *Client) searchPRs(ctx context.Context, whoFlag string) ([]PR, bool, error) {
	return SearchPRs(ctx, c.pin(c.githubHost), SearchOpts{WhoFlag: whoFlag})
}

// parseSearchPRs decodes `gh search prs --json` output into PRs. gh output is
// hostile input: each row's owner/repo (from repository.nameWithOwner) is
// routed through the canonical RefFromParts validator (anchored charset plus
// the ".."/leading-"-"/positive-number guards), so an unparseable,
// out-of-charset, or otherwise invalid row is skipped (logged), never fatal.
// gh output flows into the same git/gh sinks as user-typed refs; the two paths
// must not drift (breadcrumbFilename relies on this invariant).
//
// rawCount is the PRE-filter row count — the truncation sentinel compares IT
// (not the filtered length) against --limit, so a skipped hostile row at an
// exactly-full response can never silence the cap.
func parseSearchPRs(jsonOut string) (prs []PR, rawCount int, err error) {
	if strings.TrimSpace(jsonOut) == "" {
		return nil, 0, nil
	}
	var raw []ghSearchPR
	if err := json.Unmarshal([]byte(jsonOut), &raw); err != nil {
		return nil, 0, fmt.Errorf("parse gh search prs output: %w", err)
	}
	out := make([]PR, 0, len(raw))
	for _, r := range raw {
		owner, repo, ok := splitSlug(r.Repository.NameWithOwner)
		if !ok {
			slog.Warn("Skipping PR with unparseable repository.", "nameWithOwner", r.Repository.NameWithOwner)
			continue
		}
		ref, err := RefFromParts(owner, repo, strconv.Itoa(r.Number))
		if err != nil {
			slog.Warn("Skipping PR with invalid ref.", "nameWithOwner", r.Repository.NameWithOwner, "number", r.Number, "error", err)
			continue
		}
		labels := make([]string, 0, len(r.Labels))
		for _, l := range r.Labels {
			labels = append(labels, l.Name)
		}
		out = append(out, PR{
			Ref:       ref,
			Title:     r.Title,
			Author:    r.Author.Login,
			State:     r.State,
			IsDraft:   r.IsDraft,
			Labels:    labels,
			UpdatedAt: r.UpdatedAt,
			URL:       r.URL,
		})
	}
	return out, len(raw), nil
}

// sortPRs orders PRs deterministically by (slug, number) — the same
// tiebreak-for-stability discipline projects.Inventory applies to its rows.
func sortPRs(prs []PR) {
	sort.Slice(prs, func(i, j int) bool {
		si, sj := prs[i].Ref.Slug(), prs[j].Ref.Slug()
		if si != sj {
			return si < sj
		}
		return prs[i].Ref.Number < prs[j].Ref.Number
	})
}

// PrepResult is one PrepareMany outcome. Err captures a per-item failure in the
// degrade-to-note philosophy — one PR failing to prepare never sinks the batch.
type PrepResult struct {
	Ref     Ref
	Session Session
	Err     error
}

// PrepareMany prepares each ref concurrently and returns results aligned to the
// INPUT order — results[i] is refs[i]'s outcome. Each goroutine writes a
// distinct results[i], so there is no shared-write race and no post-sort is
// needed for determinism.
//
// Two bounds govern the fan-out: a semaphore caps total in-flight git
// checkouts, and a keyed mutex (on ref.Slug()) serializes any goroutines that
// share a clone so their checkouts never race the same repo. Per-item errors
// land in PrepResult.Err; the call itself never fails.
func (c *Client) PrepareMany(ctx context.Context, refs []Ref, cfgMax int, opts PrepareOpts) []PrepResult {
	slog.Debug("Preparing to prepare multiple PRs concurrently.", "count", len(refs))
	results := make([]PrepResult, len(refs))

	// ONE lock hold reserves every slot, before a single goroutine starts. The
	// alternative — reserving inside each goroutine — would take N holds and
	// interleave them with a peer launcher's, so a batch could half-reserve and
	// then hit the cap partway through. Nothing is held across wg.Wait() below:
	// the clones run against slots already claimed.
	reserved := make([]string, len(refs))
	reserveErr := make([]error, len(refs))
	if err := c.withLifecycleLock(ctx, "reserve", func() error {
		res, err := c.openReservation(ctx)
		if err != nil {
			return err
		}
		for i, ref := range refs {
			path, rerr := c.reserveFrom(res, ref, cfgMax, opts)
			reserved[i], reserveErr[i] = path, rerr
		}
		return nil
	}); err != nil {
		for i, ref := range refs {
			results[i] = PrepResult{Ref: ref, Err: err}
		}
		return results
	}

	km := newKeyedMutex()
	sem := make(chan struct{}, prepareConcurrency)
	var wg sync.WaitGroup

	for i, ref := range refs {
		i, ref := i, ref
		results[i].Ref = ref
		if reserveErr[i] != nil {
			results[i].Err = reserveErr[i]
			continue
		}
		refOpts := opts
		refOpts.RecordPath = reserved[i]
		wg.Add(1)
		go func() {
			defer wg.Done()

			// Take the per-repo mutex FIRST, then a semaphore slot: a goroutine
			// waiting on a busy repo must not hold a concurrency slot while it
			// blocks, or a same-repo burst would pin every slot and starve
			// distinct-repo prepares. Lock order is always slug-mutex → sem, so
			// no cycle — no deadlock.
			unlock := km.Lock(ref.Slug())
			defer unlock()

			sem <- struct{}{}
			defer func() { <-sem }()

			sess, err := c.Prepare(ctx, ref, refOpts)
			results[i].Session = sess
			results[i].Err = err
			if err != nil {
				// The reservation is now a `preparing` record with no clean
				// room behind it, which would hold its slot forever. Park it so
				// `pr repair` can settle it rather than leaking the slot.
				if merr := c.markNeedsRepair(ctx, refOpts.RecordPath, "prepare failed: "+err.Error(), reviewAt{}); merr != nil {
					slog.Error("Failed to park a reservation whose prepare failed; its slot stays reserved.",
						"ref", ref.String(), "path", refOpts.RecordPath, "error", merr)
				}
			}
		}()
	}
	wg.Wait()

	// Count outcomes for summary logging.
	succeeded := 0
	for _, r := range results {
		if r.Err == nil {
			succeeded++
		}
	}
	slog.Info("Successfully prepared PR batch.", "count", len(refs), "succeeded", succeeded, "failed", len(refs)-succeeded)
	return results
}

// keyedMutex serializes goroutines by string key. An outer mutex guards the
// map of per-key mutexes; Lock hands back an unlock func for defer.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newKeyedMutex() *keyedMutex {
	return &keyedMutex{locks: make(map[string]*sync.Mutex)}
}

// Lock blocks until the mutex for key is held, returning its unlock func.
func (k *keyedMutex) Lock(key string) (unlock func()) {
	k.mu.Lock()
	m, ok := k.locks[key]
	if !ok {
		m = &sync.Mutex{}
		k.locks[key] = m
	}
	k.mu.Unlock()

	m.Lock()
	return m.Unlock
}
