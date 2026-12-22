package pr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// List returns a presentation row for every review session recorded in the
// session-state dir whose workspace is LIVE, cleanly MISSING, or legitimately
// NONE (queued/preparing/needs-repair), sorted newest first — and the count of records it
// could NOT read.
//
// Rows are SessionSummary, not Session, because a stale record has no workspace
// to act on and must still be listable — a row the user cannot see is a row
// they cannot tear down, which is the visibility half of #212.
//
// Each breadcrumb goes through the same location+record validation as every
// other consumer; anything that fails, or whose workspace classifies invalid,
// is skipped (logged) rather than fatal — one corrupt file must not blind the
// list. But the skip is COUNTED and returned, because the log line that
// reports it lands in a handler a default install discards: an older binary
// reading a newer record, or a torn file, would otherwise vanish from the
// listing silently, exit 0, and read as a torn-down session. `pr list` prints
// the count; any arm that COUNTS records (admission) refuses on a
// nonzero value rather than proceeding on a short count.
//
// It takes the lifecycle lock so it never reads a record mid-rename.
func (c *Client) List(ctx context.Context) (summaries []SessionSummary, unreadable int, err error) {
	var skipped []unreadableRecord
	err = c.withLifecycleLock(ctx, "list", func() error {
		var lerr error
		summaries, skipped, lerr = c.listLocked()
		return lerr
	})
	return summaries, len(skipped), err
}

// unreadableRecord is a file in the session directory that this build could not
// turn into a row — a torn write, a hand edit, or a record a newer forgectl
// wrote.
//
// It carries the path and the reason because a COUNT is not actionable: every
// arm that counts records refuses while one of these exists, so the operator
// has to be told which file and why, or the refusal names no way out.
type unreadableRecord struct {
	path string
	err  error
}

// listLocked is List's core for callers that already hold the lifecycle
// lock (Cleanup). Composite verbs call this; they never re-enter List.
func (c *Client) listLocked() ([]SessionSummary, []unreadableRecord, error) {
	entries, err := os.ReadDir(c.sessionsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read pr sessions dir: %w", err)
	}
	var summaries []SessionSummary
	var skipped []unreadableRecord
	var live, missing, none int
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(c.sessionsDir, e.Name())
		// Only a regular file can be a record forgectl wrote (writeRecordAtomic
		// renames a regular temp into place). A FIFO, socket, device or symlink
		// named like one is skipped before any open, so it cannot stall the
		// listing under the lifecycle lock (forgectl#621); the record reader
		// refuses the same kinds on the descriptor if one is swapped in later.
		if !e.Type().IsRegular() {
			slog.Warn("Skipping a pr session entry that is not a regular file.",
				"path", path, "type", e.Type().String())
			continue
		}
		sum, err := c.loadSummary(path)
		if err != nil {
			slog.Warn("Skipping unreadable pr breadcrumb.", "path", path, "error", err)
			skipped = append(skipped, unreadableRecord{path: path, err: err})
			continue
		}
		switch {
		case sum.IsWorkspaceMissing():
			missing++
		case sum.IsWorkspaceLive():
			live++
		case sum.IsWorkspaceNone():
			none++
		}
		summaries = append(summaries, sum)
	}
	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].createdAt.After(summaries[j].createdAt)
	})
	// One aggregate at debug altitude. Per-record warnings above keep their
	// existing altitude; no path or ref is added here, so listing stays quiet
	// and leaks nothing new.
	slog.Debug("Listed pr session breadcrumbs.", "live", live, "missing", missing, "none", none, "unreadable", len(skipped))
	return summaries, skipped, nil
}

// loadSummary builds one presentation row: record validation, then workspace
// classification. Live and missing both yield a row; invalid is an error, so
// an unclassifiable record can never be presented as if it were understood.
func (c *Client) loadSummary(path string) (SessionSummary, error) {
	bc, _, err := loadBreadcrumbRecord(path, c.sessionsDir)
	if err != nil {
		return SessionSummary{}, err
	}
	ref, err := refFromRecord(bc)
	if err != nil {
		return SessionSummary{}, err
	}
	// A queued, preparing, or needs-repair record may have no workspace; the
	// validator has already tied that allowance to those phases
	// (allowsEmptyWorkspace), so there is nothing to classify.
	if bc.Workspace == "" {
		return SessionSummary{ref: ref, path: path, createdAt: bc.CreatedAt,
			availability: workspaceAvailabilityNone, phase: bc.Phase, repairReason: bc.RepairReason, windowID: bc.WindowID, terminalHost: bc.TerminalHost}, nil
	}
	// Live and missing are both presentable, so their errors are discarded on
	// purpose — classifyWorkspace returns the typed missing error alongside a
	// perfectly listable row, and only a consumer that ACTS on the workspace
	// (loadBreadcrumb) needs to surface it.
	avail, err := classifyWorkspace(bc.Workspace)
	switch avail {
	case workspaceAvailabilityLive, workspaceAvailabilityMissing:
	default:
		return SessionSummary{}, fmt.Errorf("breadcrumb %s: %w", termsafe.QuotePath(path), err)
	}
	return SessionSummary{ref: ref, path: path, createdAt: bc.CreatedAt, availability: avail, phase: bc.Phase, repairReason: bc.RepairReason, windowID: bc.WindowID, terminalHost: bc.TerminalHost}, nil
}

// refFromRecord restores the Ref a breadcrumb records. Locality cannot ride
// the ref string (owner "local" is only a display value); the breadcrumb's own
// flag is what restores it. Shared by the summary and session loaders so the
// two cannot drift on locality.
func refFromRecord(bc Breadcrumb) (Ref, error) {
	ref, err := ParseRef(bc.Ref)
	if err != nil {
		// Categorical (#562): ParseRef's error echoes its input, and this
		// input is read from disk.
		return Ref{}, errors.New("breadcrumb ref is malformed")
	}
	if bc.Local {
		ref = ref.asLocal()
	}
	// validateBreadcrumbRecord has already vetted a non-empty host; an empty
	// one means the configured [github] host (see Breadcrumb.Host).
	ref.Host = bc.Host
	return ref, nil
}

// loadSession validates+loads the breadcrumb at path (using the client's
// session-state dir) and reconstitutes an ACTIONABLE Session from it. It goes
// through the strict live loader, so a stale or invalid workspace is an error
// here by design — every caller of this function is about to act on Workspace.
func (c *Client) loadSession(path string) (Session, error) {
	bc, err := loadBreadcrumb(path, c.sessionsDir)
	if err != nil {
		return Session{}, err
	}
	ref, err := refFromRecord(bc)
	if err != nil {
		return Session{}, err
	}
	// Provenance is resolved through provenanceFromRecord (joint shape
	// validation) and then through EffectiveProvenance against the
	// RECONSTRUCTED ref.
	//
	// The second pass CANNOT UPGRADE a loaded record today, and is deliberately
	// kept. It does change value on some records — a non-local ref carrying an
	// unknown or absent provenance is normalized down to third-party — but no
	// record reaches operator-authored that did not already declare it, and none
	// yields operator-authored with a non-local reloaded ref. That holds because
	// provenanceFromRecord only returns that value when bc.Local is set,
	// refFromRecord makes exactly those refs local, and validateBreadcrumbRecord
	// already rejects a Local record whose owner is not the sentinel. Three
	// invariants have to hold for the pass to stay upgrade-proof, and all three
	// live in other functions. This costs one comparison and means a change to
	// any of them degrades to a refusal rather than to an unconfined shell.
	//
	// Neither pass is what stops the hostile breadcrumb end-to-end — Launch's
	// own re-check does, and a mutation probe confirms it fires alone. These are
	// depth, and each is pinned by its own unit test so it cannot be mistaken
	// for dead code.
	return Session{
		Ref:        ref,
		Workspace:  bc.Workspace,
		Agent:      bc.Agent,
		Path:       path,
		CreatedAt:  bc.CreatedAt,
		Provenance: EffectiveProvenance(ref, provenanceFromRecord(bc)),

		windowID:     bc.WindowID,
		terminalHost: bc.TerminalHost,
	}, nil
}

// remediateMissingWorkspace appends teardown guidance to err, but ONLY when
// the failure is a cleanly missing workspace — the one state `pr teardown` can
// actually resolve.
//
// The gate is errors.As on the typed missing error, never
// errors.Is(err, fs.ErrNotExist). A dangling final symlink, an unresolvable
// parent, and a resolution race all wrap the same OS cause while being
// invalid; telling a user to run teardown for those would be advising a
// deletion the teardown path is going to refuse anyway.
func remediateMissingWorkspace(path string, err error) error {
	var missing *workspaceMissingError
	if !errors.As(err, &missing) {
		return err
	}
	return fmt.Errorf("%w — its workspace is gone, so there is nothing to attach to; "+
		"discard the leftover breadcrumb with `forgectl pr teardown %q`", err, path)
}

// Attach jumps to the review window for the breadcrumb at path. It validates
// the breadcrumb (location + content) BEFORE any host argv is built, so a
// hostile path cannot steer the host at an arbitrary target.
func (c *Client) Attach(ctx context.Context, path string) error {
	sess, err := c.loadSession(path)
	if err != nil {
		return remediateMissingWorkspace(path, err)
	}
	name, err := ReviewWindowName(sess.Ref)
	if err != nil {
		return err
	}
	// Attach runs outside the lifecycle lock, so a hung host risks no lock —
	// but it would leave `pr attach` waiting until Ctrl-C. The resolve gets the
	// same bound the locked reads use; the select below is the interactive
	// jump itself and stays on the caller's ctx.
	tctx, done := c.boundedTmux(ctx)
	at := sess.at()
	host, noun := at.words().program, at.words().noun
	window, err := c.resolveReviewWindow(tctx, sess.Ref, at)
	timedOut := err != nil && (tctx.Err() != nil || errors.Is(err, context.DeadlineExceeded))
	done()
	if timedOut {
		return fmt.Errorf("select review %[1]s %[2]q: %[3]s did not answer within %[4]s; retry once %[3]s responds: %[5]w",
			noun, name, host, c.tmuxBudgetLimit(), err)
	}
	if errors.Is(err, ErrReviewAmbiguous) {
		return fmt.Errorf("select review %[1]s %[2]q: %[3]w — more than one %[1]s carries this review's name; "+
			"close the ones that are not the review, then settle the record with 'forgectl pr repair'", noun, name, err)
	}
	if err != nil && !errors.Is(err, ErrReviewGone) {
		return fmt.Errorf("select review %s %q: %s could not say whether it exists, so nothing was selected: %w",
			noun, name, host, err)
	}
	if err != nil && at.terminalHost != "" {
		return fmt.Errorf("select review terminal %q: %w; discard the session with `forgectl pr teardown %s`",
			name, err, termsafe.QuotePath(path))
	}
	if err != nil {
		return fmt.Errorf("select review window %q: %w — the window may predate a "+
			"forgectl upgrade that renamed review windows; relaunch the review with `pr <ref>`", name, err)
	}
	if err := c.hostFor(at.terminalHost).Focus(ctx, window); err != nil {
		return fmt.Errorf("select review %s %q: %w", noun, name, err)
	}
	return nil
}

// Open opens a fresh shell rooted at the review workspace — a way into the
// clean room without disturbing the review agent. It validates the breadcrumb
// before touching the host, and always opens on the host new reviews use: a
// shell needs only the workspace, whichever version prepared it.
func (c *Client) Open(ctx context.Context, path string) error {
	sess, err := c.loadSession(path)
	if err != nil {
		return remediateMissingWorkspace(path, err)
	}
	slog.Debug("Opening workspace window.", "workspace", sess.Workspace)
	// A shell window is NOT the review — it is a second, non-authoritative
	// window under the same key, distinguished by its role in the digest rather
	// than by a "-shell" suffix on the review's name. A suffix was both losable
	// to the name bound and indistinguishable from a review window whose own
	// label happened to end that way.
	name, err := shellWindowName(sess.Ref)
	if err != nil {
		return err
	}
	return c.host.OpenShell(ctx, name, sess.Workspace)
}
