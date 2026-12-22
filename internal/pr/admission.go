package pr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// DefaultMaxConcurrentReviews is the review-window cap applied when
// [pr].max_concurrent is unset or non-positive in config.toml.
const DefaultMaxConcurrentReviews = 4

// reviewWindowPrefix is the prefix of every review's name on its host.
// ReviewWindowName() (launch.go) builds off this constant directly rather than a
// re-hardcoded literal, so the two can never drift apart.
const reviewWindowPrefix = "pr-"

// MaxConcurrentReviews resolves the configured cap: any non-positive value
// (unset, zero, or negative) falls back to DefaultMaxConcurrentReviews.
func MaxConcurrentReviews(cfgMax int) int {
	if cfgMax <= 0 {
		return DefaultMaxConcurrentReviews
	}
	return cfgMax
}

// countableWindows is the host's listing for COUNTING reviews: a host that has
// exited (ErrReviewHostExited — tmux 3.4 leaves its socket behind on every
// exit, including when the last review window closes) holds no reviews, so it
// counts as zero rather than as an unreadable host (forgectl#786). Every other
// failure stays an error.
//
// It is for counts and for listings shown to an operator ONLY. It must never
// feed a "gone" verdict or anything that destroys state: a refused connect
// proves no server listens now, not that a crashed server's panes died with
// it (#746, #765). reviewViews — which gates repair's rollback and forget,
// and prune — and VerifyDispatched, which reports reviews
// gone, keep the strict listing for exactly that reason.
func (c *Client) countableWindows(ctx context.Context, known []ReviewKey) ([]HostedReview, error) {
	reviews, err := c.host.List(ctx, known)
	if errors.Is(err, ErrReviewHostExited) {
		return nil, nil
	}
	return reviews, err
}

// countUnreadable says the review count could not be read, and what to check.
func (c *Client) countUnreadable() string {
	if c.terminalHost == "" {
		return "the tmux review window count could not be read; check `tmux list-windows -a`, then retry"
	}
	return "the count of running reviews could not be read from herdr-core; check `hc ls --all`, then retry"
}

// mayBeRunning reports whether a listed row can hold a review slot. A finished
// review does not: its command has exited. One whose state the host could not
// tell does.
func mayBeRunning(r HostedReview) bool {
	return r.State != StateFinished && r.State != StateGone
}

// LiveReviews counts the reviews the host holds whose name starts with
// reviewWindowPrefix and that have not finished — the live count of in-flight
// review launches. ok is false only when the count genuinely could not be read
// (see countableWindows); a host with no matching review is a legitimate zero,
// not a failure.
//
// It reads no records, so it gives the host no identities; admission, which
// does, counts through reviewWindowSnapshot.
//
// The host's listing is the sole input, deliberately: an earlier version asked
// tmux "does the session exist" first, which swallowed a transport failure as
// "absent, zero windows" and let the cap fail OPEN (see tmuxHost.List).
//
// One residual IS accepted here, deliberately conservative: a user-named
// "pr-*" window unrelated to a review gets counted too, which only makes
// admission MORE conservative (fewer slots granted), never less.
func (c *Client) LiveReviews(ctx context.Context) (n int, ok bool) {
	wins, err := c.countableWindows(ctx, nil)
	if err != nil {
		return 0, false
	}
	count := 0
	for _, w := range wins {
		if mayBeRunning(w) && strings.HasPrefix(w.Name, reviewWindowPrefix) {
			count++
		}
	}
	return count, true
}

// WindowLive reports whether ref's review is running on the client's host. ok
// is false when that could not be read at all — callers MUST render it as
// "unknown" rather than "gone", because a transport-level failure is
// indistinguishable from a vanished review if the two are collapsed.
//
// Why this exists: tmux destroys a window with its command, so a review agent
// that dies seconds after launch (a rejected model, a bad flag, a missing
// binary) leaves a record that says active forever. This is the read that tells
// the truth.
func (c *Client) WindowLive(ctx context.Context, ref Ref) (live bool, ok bool) {
	state, err := c.reviewStateByName(ctx, ref, reviewAt{terminalHost: c.terminalHost, byName: true})
	return state == StateLive, err == nil
}

// reviewStateByName is the state of any review that carries ref's name on the
// host at names, with one the host could not settle returned as an error. It
// keeps the reason, for a refusal that must tell the operator what to do next:
// an exited host (ErrReviewHostExited) has a remedy an unreadable one in
// general does not (forgectl#805). With a nil error the state is live, finished
// or gone, and only gone means nothing is left on the host.
func (c *Client) reviewStateByName(ctx context.Context, ref Ref, ats ...reviewAt) (ReviewState, error) {
	name, err := ReviewWindowName(ref)
	if err != nil {
		// Launch derives the same name, so no review of ours can carry it.
		return StateGone, nil
	}
	view := c.reviewViews(ctx, []Ref{ref}, map[string][]reviewAt{name: ats})[ref]
	return view.state, view.err
}

// recordedReviewState is the state of the one review a record describes. A
// herdr-core record names its review exactly, so a newer review of the same PR
// does not answer for it; tmux knows only the name.
func (c *Client) recordedReviewState(ctx context.Context, ref Ref, at reviewAt) (ReviewState, error) {
	if at.terminalHost == "" {
		return c.reviewStateByName(ctx, ref, at)
	}
	tctx, done := c.boundedTmux(ctx)
	defer done()
	review, err := c.resolveReviewWindow(tctx, ref, at)
	if errors.Is(err, ErrReviewGone) {
		return StateGone, nil
	}
	if err != nil {
		return StateUnknown, err
	}
	return review.State, nil
}

// WindowsLive gives every record's review a state, by the record's path, from
// ONE listing per host — the shape `pr repair` needs, where a per-record probe
// would fork a process per session. StateUnknown means "could not tell", and is
// never folded into gone: a review that cannot be read affects its own record
// and no other.
//
// Two records of one PR are told apart, because their reviews are: a parked
// record beside a running review must not read as live. tmux knows only the
// name, so there two records do share an answer.
//
// It reads the STRICT listing: an exited tmux server is unknown here, not "no
// window is live" (#786; the same-server proof of #746). WindowsLiveForListing
// is the display-only variant.
func (c *Client) WindowsLive(ctx context.Context, records []SessionSummary) map[string]ReviewState {
	views := c.recordViews(ctx, records)
	states := make(map[string]ReviewState, len(views))
	for path, view := range views {
		states[path] = view.state
	}
	return states
}

// WindowsLiveForListing is WindowsLive for `pr list`'s display: an exited tmux
// server's leftover socket reads as no live window, the way countableWindows
// counts it, not as an unreadable tmux (forgectl#786). It must never gate an
// action.
//
// hostExited reports that tmux read exactly that state, so the display can say
// "no tmux server" rather than "window gone" (forgectl#805): the strict reads
// refuse to reach "gone" on the same evidence, and the harsher label sends an
// operator to teardown. Only a review an older forgectl started can be on tmux.
func (c *Client) WindowsLiveForListing(ctx context.Context, records []SessionSummary) (states map[string]ReviewState, hostExited bool) {
	views := c.recordViews(ctx, records)
	states = make(map[string]ReviewState, len(views))
	for path, view := range views {
		states[path] = view.state
		if view.state == StateUnknown && errors.Is(view.err, ErrReviewHostExited) {
			states[path], hostExited = StateGone, true
		}
	}
	return states, hostExited
}

// recordViews reads each host's strict listing once and gives every record the
// state of its own review.
func (c *Client) recordViews(ctx context.Context, records []SessionSummary) map[string]reviewView {
	names := make([]string, 0, len(records))
	for _, r := range records {
		if name, err := ReviewWindowName(r.ref); err == nil {
			names = append(names, name)
		}
	}
	keys, _ := c.reviewKeys(names, c.recordedReviews(records))
	listed := c.listReviews(ctx, keys)
	out := make(map[string]reviewView, len(records))
	for _, r := range records {
		view := reviewView{state: StateGone}
		name, err := ReviewWindowName(r.ref)
		at, asked := c.placeOf(r)
		switch {
		case err != nil || !asked || at.neverStarted():
		case at.unreadable():
			view = reviewView{state: StateUnknown, err: errReviewStateUnknown}
		default:
			for _, row := range listed[at.terminalHost] {
				if row.name == name && at.names(row.id) && stateClaim(row.state) > stateClaim(view.state) {
					view = row.reviewView
				}
			}
		}
		out[r.path] = view
	}
	return out
}

// placeOf is where a record says its review is. ok is false for a tmux record
// that never reached a launch, once new reviews run elsewhere: nothing was
// started, and a machine with no older review must never run tmux.
func (c *Client) placeOf(r SessionSummary) (at reviewAt, ok bool) {
	return reviewAt{terminalHost: r.terminalHost, id: r.windowID},
		r.terminalHost != "" || c.terminalHost == "" || mayHaveStarted(r.phase)
}

// recordedReviews is where the caller's records say their reviews are, by
// review NAME: two refs that differ only in GitHub host share one name, and so
// one review slot, so a key that told them apart would lose an identity. A name
// can have more than one record. One that placeOf rules out is left out.
func (c *Client) recordedReviews(records []SessionSummary) map[string][]reviewAt {
	out := make(map[string][]reviewAt, len(records))
	for _, r := range records {
		name, err := ReviewWindowName(r.ref)
		if err != nil {
			continue
		}
		ats := out[name]
		if at, ok := c.placeOf(r); ok {
			ats = append(ats, at)
		}
		out[name] = ats // present even when empty: the name has a record
	}
	return out
}

// reviewKeys is what to ask each host about: every name once per place a record
// puts it. A name with no record at all is asked of the client's own host.
// unknown holds the reviews no host can settle, because the identity recorded
// for them cannot be read.
func (c *Client) reviewKeys(names []string, recorded map[string][]reviewAt) (keys map[string][]ReviewKey, unknown []HostedReview) {
	keys = make(map[string][]ReviewKey)
	seen := make(map[string]map[ReviewKey]bool)
	for _, name := range names {
		ats, has := recorded[name]
		if !has {
			ats = []reviewAt{{terminalHost: c.terminalHost, byName: true}}
		}
		for _, at := range ats {
			key := ReviewKey{Name: name, ID: at.id}
			if at.neverStarted() || seen[at.terminalHost][key] {
				continue
			}
			if seen[at.terminalHost] == nil {
				seen[at.terminalHost] = make(map[ReviewKey]bool)
			}
			seen[at.terminalHost][key] = true
			if at.unreadable() {
				unknown = append(unknown, unknownRows([]ReviewKey{key})...)
				continue
			}
			keys[at.terminalHost] = append(keys[at.terminalHost], key)
		}
	}
	return keys, unknown
}

// reviewView is one review's state, with the reason when it is unknown.
type reviewView struct {
	state ReviewState
	err   error
}

// listedReview is one row of a host's listing.
type listedReview struct {
	name, id string
	reviewView
}

// listReviews reads each host's strict listing once. A host that could not be
// read gives every key asked of it an unknown row, with the error.
//
// Each read is bounded by lockedTmuxBudget: repair and prune call this under
// the lifecycle lock, and a timeout is an error — "unknown", which every
// caller already treats as a review that may be running.
func (c *Client) listReviews(ctx context.Context, keys map[string][]ReviewKey) map[string][]listedReview {
	out := make(map[string][]listedReview, len(keys))
	for terminalHost, known := range keys {
		tctx, done := c.boundedTmux(ctx)
		rows, err := c.hostFor(terminalHost).List(tctx, known)
		done()
		if err != nil {
			rows = unknownRows(known)
		}
		for _, row := range rows {
			view := reviewView{state: row.State}
			if stateClaim(row.State) == stateClaim(StateUnknown) {
				view = reviewView{state: StateUnknown, err: errReviewStateUnknown}
				if err != nil {
					view.err = err
				}
			}
			out[terminalHost] = append(out[terminalHost], listedReview{name: row.Name, id: row.ID, reviewView: view})
		}
	}
	return out
}

// reviewViews reads each host's strict listing once and gives every ref a
// state. A ref with no row is gone, because List reports any doubt itself; two
// rows with one name give the state that claims the most (stateClaim). A host
// that could not be read leaves the refs recorded on it unknown, and only them.
//
// The name comparison is exact, against ReviewWindowName(ref).
func (c *Client) reviewViews(ctx context.Context, refs []Ref, recorded map[string][]reviewAt) map[Ref]reviewView {
	names := make(map[Ref]string, len(refs))
	ordered := make([]string, 0, len(refs))
	for _, ref := range refs {
		name, err := ReviewWindowName(ref)
		if err != nil {
			// A ref with no derivable identity has no review to be live. Reporting
			// it as gone is correct AND safe: launch derives the same name, so no
			// review of ours can carry it, and the ref will fail closed at the seam
			// that acts on it.
			slog.Debug("Skipping liveness for a ref with no derivable session identity.",
				"ref", ref.String(), "error", err)
			continue
		}
		names[ref] = name
		ordered = append(ordered, name)
	}
	byName := make(map[string]reviewView)
	claim := func(name string, view reviewView) {
		if seen, ok := byName[name]; !ok || stateClaim(view.state) > stateClaim(seen.state) {
			byName[name] = view
		}
	}
	keys, unknown := c.reviewKeys(ordered, recorded)
	for _, row := range unknown {
		claim(row.Name, reviewView{state: StateUnknown, err: errReviewStateUnknown})
	}
	for _, rows := range c.listReviews(ctx, keys) {
		for _, row := range rows {
			claim(row.name, row.reviewView)
		}
	}
	out := make(map[Ref]reviewView, len(refs))
	for _, ref := range refs {
		out[ref] = reviewView{state: StateGone}
		if name, ok := names[ref]; ok {
			if view, listed := byName[name]; listed {
				out[ref] = view
			}
		}
	}
	return out
}

// stateClaim orders states by how much they stop a caller from removing.
func stateClaim(s ReviewState) int {
	switch s {
	case StateLive:
		return 3
	case StateFinished:
		return 1
	case StateGone:
		return 0
	default:
		return 2
	}
}

// VerifyDispatched performs one delayed window snapshot for a whole launch
// batch and returns the dispatches that are no longer running: no live row
// carries both their identity and their name. A review that already finished
// is one of them. Errors leave liveness unknown and never fabricate gone
// reviews, and that includes an exited server's leftover socket
// (ErrReviewHostExited):
// reading it as "no windows" would report every dispatch gone on the strength
// of a refused connect alone (#786, #765).
func (c *Client) VerifyDispatched(ctx context.Context, dispatches []Dispatch) ([]Dispatch, error) {
	if len(dispatches) == 0 {
		return nil, nil
	}
	if err := c.dispatchWait(ctx); err != nil {
		return nil, fmt.Errorf("wait to verify review dispatches: %w", err)
	}
	// Every ref here was keyable at launch, so a failure to derive a name now is
	// a real fault, not a gone review. Erroring the batch leaves liveness
	// unknown, which the contract above requires; reporting it gone would
	// fabricate one.
	keys := make([]ReviewKey, 0, len(dispatches))
	for _, dispatch := range dispatches {
		name, err := ReviewWindowName(dispatch.Ref)
		if err != nil {
			return nil, fmt.Errorf("verify review dispatches: %w", err)
		}
		keys = append(keys, ReviewKey{Name: name, ID: dispatch.WindowID})
	}
	rows, err := c.host.List(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("verify review dispatches: %w", err)
	}
	live := make(map[ReviewKey]bool, len(rows))
	unknown := make(map[string]bool)
	for _, row := range rows {
		switch row.State {
		case StateLive:
			live[ReviewKey{Name: row.Name, ID: row.ID}] = true
		case StateFinished, StateGone:
		default:
			unknown[row.Name] = true
		}
	}
	var gone []Dispatch
	for i, dispatch := range dispatches {
		switch {
		case live[keys[i]]:
		case unknown[keys[i].Name]:
			return nil, fmt.Errorf("verify review dispatches: %s: %w", dispatch.Ref.String(), errReviewStateUnknown)
		default:
			gone = append(gone, dispatch)
		}
	}
	return gone, nil
}

// Admit resolves the concurrency cap from cfgMax (via MaxConcurrentReviews)
// and reports the live count and how many more reviews may launch right now.
// It is the sole place that resolves cfgMax — callers pass the raw
// [pr].max_concurrent value through unresolved rather than pre-resolving it
// themselves, so there is exactly one interpretation of "unset or
// non-positive" in the whole call path.
//
// ok is false when the live count could not be read — callers MUST treat
// that as fail-closed and refuse to launch anything rather than assume free
// capacity.
// It counts RECORDS as well as windows: a session in preparing, prepared, or
// launching has reserved a slot whose window does not exist yet (or died
// before anyone observed it), and counting only tmux would hand that slot out
// twice. `queued` and `needs-repair` do not occupy — the first has reserved
// nothing, the second is the operator's call through `pr repair`.
func (c *Client) Admit(ctx context.Context, cfgMax int) (max, live, free int, ok bool) {
	max = MaxConcurrentReviews(cfgMax)
	err := c.withLifecycleLock(ctx, "admit", func() error {
		var lerr error
		live, lerr = c.occupiedLocked(ctx)
		return lerr
	})
	if err != nil {
		slog.Warn("Refusing to report free review slots: the occupancy count could not be read.", "error", err)
		return max, 0, 0, false
	}
	free = max - live
	if free < 0 {
		free = 0
	}
	return max, live, free, true
}

// occupiedLocked counts the review slots in use: live `pr-` windows plus every
// record in preparing/prepared/launching whose derived window is NOT already
// among them (counting both would double-count a healthy in-flight launch).
//
// It refuses — rather than returning a short count — when any record could not
// be read or when tmux could not be read at all. A count that silently omits
// what it could not see is the shape that hands out an occupied slot.
func (c *Client) occupiedLocked(ctx context.Context) (int, error) {
	summaries, unreadable, err := c.listLocked()
	if err != nil {
		return 0, err
	}
	if len(unreadable) > 0 {
		return 0, fmt.Errorf("%d session record(s) could not be read, so the review count would be short — "+
			"settle them with 'forgectl pr repair' before launching", len(unreadable))
	}
	return c.occupancyFrom(ctx, summaries)
}

// occupiesASlot reports whether a recorded phase holds a review slot.
func occupiesASlot(p Phase) bool {
	return p == PhasePreparing || p == PhasePrepared || p == PhaseLaunching
}

// errReviewCapReached is the admission refusal. It carries the numbers the
// CLI's three-line message renders, so the wording lives at the surface and
// the decision lives here.
type errReviewCapReached struct {
	Max  int
	Live int
}

func (e *errReviewCapReached) Error() string {
	return fmt.Sprintf("review cap reached (max %d, %d running) — nothing prepared", e.Max, e.Live)
}

// reserve claims one review slot for ref and writes the `preparing` record
// that holds it, all under ONE lock hold.
//
// The hold covers the count and the write and nothing else: the clone that
// follows runs outside the lock, against a slot already reserved. That is the
// whole point of the phase record — it bridges the long operations the lock
// must never span.
//
// It refuses at the cap, on any unreadable record, and on a ref that already
// has a record in any phase but needs-repair (naming that record). A refusal
// writes nothing.
func (c *Client) reserve(ctx context.Context, ref Ref, cfgMax int, opts PrepareOpts) (string, error) {
	var path string
	err := c.withLifecycleLock(ctx, "reserve", func() error {
		p, err := c.reserveLocked(ctx, ref, cfgMax, opts)
		path = p
		return err
	})
	return path, err
}

// reservation is one lock hold's view of the world: the records that existed
// when the hold began, and how many slots they and tmux account for. A BATCH
// of reservations shares one — reading the directory and forking tmux once per
// ref would be N times the cost and, worse, would let the two disagree with
// each other partway through a batch.
type reservation struct {
	summaries []SessionSummary
	occupied  int
}

// openReservation takes the one snapshot a lock hold reserves against.
func (c *Client) openReservation(ctx context.Context) (*reservation, error) {
	summaries, unreadable, err := c.listLocked()
	if err != nil {
		return nil, err
	}
	if len(unreadable) > 0 {
		slog.Error("Refusing to reserve a review slot: some session records could not be read.",
			"unreadable", len(unreadable), "first", unreadable[0].path)
		return nil, fmt.Errorf("%d session record(s) could not be read, so the review count would be short — "+
			"settle them with 'forgectl pr repair' before launching", len(unreadable))
	}
	occupied, err := c.occupancyFrom(ctx, summaries)
	if err != nil {
		return nil, err
	}
	return &reservation{summaries: summaries, occupied: occupied}, nil
}

// reserveLocked is reserve's core for a caller already holding the lock.
func (c *Client) reserveLocked(ctx context.Context, ref Ref, cfgMax int, opts PrepareOpts) (string, error) {
	res, err := c.openReservation(ctx)
	if err != nil {
		return "", err
	}
	return c.reserveFrom(res, ref, cfgMax, opts)
}

// reserveFrom claims one slot against an open reservation, accounting for it
// so the next ref in the same batch sees it.
func (c *Client) reserveFrom(res *reservation, ref Ref, cfgMax int, opts PrepareOpts) (string, error) {
	maxN := MaxConcurrentReviews(cfgMax)
	summaries := res.summaries
	if existing, ok := recordForRef(summaries, ref); ok {
		slog.Error("Refusing to reserve a review slot: the ref already has a session record.",
			"ref", ref.String(), "path", existing.Path(), "phase", string(existing.Phase()))
		return "", duplicateRecordRefusal(ref, existing)
	}
	if res.occupied >= maxN {
		slog.Warn("Refusing to reserve a review slot: the concurrency cap is reached.",
			"max", maxN, "occupied", res.occupied, "ref", ref.String())
		return "", &errReviewCapReached{Max: maxN, Live: res.occupied}
	}
	if i, ok := queuedRecordForRef(summaries, ref); ok {
		return c.reserveQueuedRecord(res, i, ref, maxN, opts)
	}
	bc := Breadcrumb{
		Ref:        ref.String(),
		Host:       c.recordHost(ref),
		Agent:      opts.Agent,
		CreatedAt:  time.Now().UTC(),
		Local:      ref.IsLocal(),
		Provenance: EffectiveProvenance(ref, opts.Provenance).persisted(),
		Version:    breadcrumbVersion,
		Phase:      PhasePreparing,
		Revision:   1,

		TerminalHost: c.terminalHost,
	}
	path, err := writeBreadcrumbFS(c.fs, c.sessionsDir, ref, bc)
	if err != nil {
		return "", err
	}
	// Account for the slot this call just took, so the next ref in the same
	// batch cannot be granted it too.
	res.occupied++
	res.summaries = append(res.summaries, SessionSummary{
		ref: ref, path: path, createdAt: bc.CreatedAt,
		availability: workspaceAvailabilityNone, phase: PhasePreparing, terminalHost: c.terminalHost,
	})
	slog.Info("Successfully reserved a review slot.", "ref", ref.String(), "path", path, "max", maxN, "occupied", res.occupied)
	return path, nil
}

// occupancyFrom counts slots from an already-taken listing, so a caller that
// has one does not pay for a second directory walk (and cannot disagree with
// itself about what was on disk).
func (c *Client) occupancyFrom(ctx context.Context, summaries []SessionSummary) (int, error) {
	liveWindows, names, ok := c.reviewWindowSnapshot(ctx, summaries)
	if !ok {
		return 0, errors.New(c.countUnreadable())
	}
	return occupancyFromSnapshot(summaries, liveWindows, names), nil
}

// reviewWindowSnapshot reads each host's listing ONCE and answers both
// questions admission asks of it: how many reviews are live, and which review
// names exist. Two separate reads would fork twice per decision and — worse —
// could disagree with each other, since the host moves between them.
//
// Every caller holds the lifecycle lock (admit, reserve, PrepareMany's batch
// reserve), so each read is bounded by lockedTmuxBudget; a timeout is ok=false,
// which refuses the admission rather than granting a slot.
//
// tmux is read only while an older forgectl's review is recorded, and it cannot
// block new ones: when it does not answer, each of those records counts as
// running, which is the most there can be.
func (c *Client) reviewWindowSnapshot(ctx context.Context, records []SessionSummary) (live int, names map[string]bool, ok bool) {
	recorded := c.recordedReviews(records)
	all := make([]string, 0, len(recorded))
	for name := range recorded {
		all = append(all, name)
	}
	keys, unknown := c.reviewKeys(all, recorded)

	tctx, done := c.boundedTmux(ctx)
	wins, err := c.countableWindows(tctx, keys[c.terminalHost])
	done()
	if err != nil {
		return 0, nil, false
	}
	wins = append(wins, unknown...)
	if older := keys[""]; c.terminalHost != "" && len(older) > 0 {
		tctx, done := c.boundedTmux(ctx)
		rows, err := c.older.List(tctx, older)
		done()
		switch {
		case errors.Is(err, ErrReviewHostExited):
		case err != nil:
			wins = append(wins, unknownRows(older)...)
		default:
			wins = append(wins, rows...)
		}
	}

	// A parked record holds no slot. One whose host cannot tell stays that way:
	// the operator already knows about it, and it may never be settled.
	parked := make(map[string]bool, len(records))
	for _, r := range records {
		if name, err := ReviewWindowName(r.ref); err == nil {
			was, seen := parked[name]
			parked[name] = r.phase == PhaseNeedsRepair && (was || !seen)
		}
	}
	names = make(map[string]bool, len(wins))
	for _, w := range wins {
		// A finished row must not stand in for a new launch of the same ref:
		// its record has to keep counting until its own review exists.
		if !mayBeRunning(w) || (w.State != StateLive && parked[w.Name]) {
			continue
		}
		names[w.Name] = true
		if strings.HasPrefix(w.Name, reviewWindowPrefix) {
			live++
		}
	}
	return live, names, true
}

// occupancyFromSnapshot adds the RECORD term to the live-window count: a
// session in preparing/prepared/launching holds a slot whose window does not
// exist yet, and one whose window DOES exist is already counted by the live
// tally — so only the windowless ones are added.
//
// A ref with no derivable window name counts as occupied. That is the
// conservative direction on purpose: it can only grant fewer slots, never more.
func occupancyFromSnapshot(summaries []SessionSummary, liveWindows int, names map[string]bool) int {
	reserved := 0
	for _, s := range summaries {
		if !occupiesASlot(s.Phase()) {
			continue
		}
		name, err := ReviewWindowName(s.Ref())
		if err != nil || !names[name] {
			reserved++
		}
	}
	return liveWindows + reserved
}

// reserveQueuedRecord takes over the `queued` record an older build left for
// ref: it rewrites that record in place as this launch's reservation, in one
// atomic write, so there is never a second record for the ref. Everything the
// new launch decides replaces what was queued, including the creation time
// that `pr cleanup <date>` selects on.
func (c *Client) reserveQueuedRecord(res *reservation, i int, ref Ref, maxN int, opts PrepareOpts) (string, error) {
	path := res.summaries[i].path
	createdAt := time.Now().UTC()
	if err := c.transitionLocked(path, PhaseQueued, PhasePreparing, func(bc *Breadcrumb) error {
		bc.Ref = ref.String()
		bc.Host = c.recordHost(ref)
		bc.Agent = opts.Agent
		bc.CreatedAt = createdAt
		bc.Local = ref.IsLocal()
		bc.Provenance = EffectiveProvenance(ref, opts.Provenance).persisted()
		bc.Attempts, bc.LastError, bc.LastAttempt = 0, "", time.Time{}
		bc.TerminalHost = c.terminalHost
		return nil
	}); err != nil {
		return "", err
	}
	res.occupied++
	res.summaries[i] = SessionSummary{
		ref: ref, path: path, createdAt: createdAt,
		availability: workspaceAvailabilityNone, phase: PhasePreparing, terminalHost: c.terminalHost,
	}
	slog.Info("Successfully reserved a review slot over a queued record.",
		"ref", ref.String(), "path", path, "max", maxN, "occupied", res.occupied)
	return path, nil
}

// queuedRecordForRef finds the `queued` record a launch of ref replaces.
func queuedRecordForRef(summaries []SessionSummary, ref Ref) (int, bool) {
	for i, s := range summaries {
		if s.Phase() == PhaseQueued && s.Ref().sameIdentity(ref) {
			return i, true
		}
	}
	return 0, false
}

// recordForRef finds an existing record for ref that BLOCKS a new reservation.
// A needs-repair record does not block: it is the state an operator is
// expected to settle, and refusing a fresh launch on it would make a crashed
// session permanently un-relaunchable. A queued record does not block either:
// nothing will ever start it, and the launch replaces it.
func recordForRef(summaries []SessionSummary, ref Ref) (SessionSummary, bool) {
	for _, s := range summaries {
		// Host is not part of the session identity: the record and the new
		// request share one window name and record slot whatever host each
		// names, so a same-numbered PR on another host is a duplicate here.
		if !s.Ref().sameIdentity(ref) {
			continue
		}
		if s.Phase() == PhaseNeedsRepair || s.Phase() == PhaseQueued {
			continue
		}
		return s, true
	}
	return SessionSummary{}, false
}

// duplicateRecordRefusal is the refusal `reserve` gives when a ref already
// holds a blocking record.
func duplicateRecordRefusal(ref Ref, existing SessionSummary) error {
	return fmt.Errorf("%s already has a session record at %s (phase %s); "+
		"discard it with 'forgectl pr teardown %s' or settle it with 'forgectl pr repair'",
		ref.String(), existing.Path(), phaseOrLegacy(existing.Phase()), existing.Path())
}

// phaseOrLegacy renders a phase for an operator-facing message, naming the one
// state that has no phase rather than printing an empty string at them.
func phaseOrLegacy(p Phase) string {
	if p == "" {
		return "legacy, no phase"
	}
	return string(p)
}
