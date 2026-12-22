package pr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Phase is the durable lifecycle state of one review-session record. It is
// what the record SAYS; whether the review is still on its host is observed
// separately (WindowsLive) and rendered beside it, never folded into it.
//
// A legacy record (no version field) has no phase. Every consumer that needs
// one treats it as active with an unknown window — conservative, and it
// costs nothing because a legacy record never occupies a slot.
type Phase string

const (
	// PhaseQueued is a record an older build wrote for a review it deferred.
	// Nothing writes or starts one now. It holds no slot and blocks no launch:
	// launching the same ref replaces it, and `pr teardown` discards it.
	PhaseQueued Phase = "queued"
	// PhasePreparing is a reserved slot with the clone in flight.
	PhasePreparing Phase = "preparing"
	// PhasePrepared has a live workspace and no launch yet.
	PhasePrepared Phase = "prepared"
	// PhaseLaunching is fsynced BEFORE the host is asked to start anything, and
	// holds the identity the host will be asked for, so a crash between the two
	// leaves a record that says exactly where it died.
	PhaseLaunching Phase = "launching"
	// PhaseActive carries a validated native window identity.
	PhaseActive Phase = "active"
	// PhaseNeedsRepair is written when a transition could not prove its own
	// outcome; it always carries a reason.
	PhaseNeedsRepair Phase = "needs-repair"
)

// knownPhases is the roster of phases this build knows, in lifecycle order.
// It is the single source of truth: valid() and KnownPhases() both read it, so
// a phase added here is recognised everywhere without a second list to update.
var knownPhases = [...]Phase{
	PhaseQueued, PhasePreparing, PhasePrepared, PhaseLaunching, PhaseActive, PhaseNeedsRepair,
}

// KnownPhases returns every phase this build knows, in lifecycle order. Each
// call returns a fresh slice, so a caller cannot mutate the roster. Tests
// range over it instead of hand-listing phases, so a newly added phase is
// covered rather than silently skipped.
func KnownPhases() []Phase {
	return append([]Phase(nil), knownPhases[:]...)
}

// valid reports whether p is one of the phases this build knows (knownPhases).
// An unknown phase on a version-2 record is refused at validation rather than
// mapped to anything, because a phase this build cannot name is one it cannot
// reason about.
func (p Phase) valid() bool {
	for _, k := range knownPhases {
		if p == k {
			return true
		}
	}
	return false
}

// allowsEmptyWorkspace reports whether a record in phase p may carry no
// workspace.
//
// Queued and preparing have not cloned anything yet. needs-repair joins them
// because a reservation whose clone FAILED has no workspace either, and parking
// it is the only thing that stops its slot leaking — a rule that refused the
// park would leave the record stuck in preparing, holding capacity, with no
// reason recorded anywhere. What makes that safe is that the diagnostic lives
// in repairReason, which needs-repair already requires, and that
// discardRecordOnly settles a workspace-less record without ever reaching a
// facility that deletes directories.
func (p Phase) allowsEmptyWorkspace() bool {
	return p == PhaseQueued || p == PhasePreparing || p == PhaseNeedsRepair
}

// anyPhase is the wildcard `from` for a transition that must land regardless
// of where the record currently sits — only needs-repair uses it, because the
// whole point of that phase is that the writer could not prove which side of a
// mutation it died on.
const anyPhase Phase = ""

// errLegacyRecordNoTransition refuses to move a record that predates phases.
// A legacy record carries no revision, so there is nothing to compare and
// write against; the ways out are `pr teardown` (which converts it to a v2
// needs-repair record when it has to park it, forgectl#696) and
// `pr repair --adopt-window`, which converts it to active.
var errLegacyRecordNoTransition = errors.New(
	"this is a legacy session record with no phase; it accepts no transition — " +
		"settle it with 'forgectl pr repair <breadcrumb> --apply --adopt-window' or discard it with 'forgectl pr teardown <breadcrumb>'")

// transition moves the record at path from one phase to the next under the
// lifecycle lock.
//
// THE CRASH-SAFETY CONTRACT: it re-reads the record under the lock (what a
// caller read earlier is a claim, not a fact), refuses when the on-disk phase
// is not `from`, applies mut, increments Revision, and writes with the
// revision it just read as the compare-and-write expectation. A mismatch means
// a peer forgectl moved the record between the read and the write: it re-reads
// and retries ONCE, and a second mismatch surfaces to the caller as a skip.
//
// It is the locked shell; every composite verb that already holds the lock
// calls transitionLocked instead, because the lock is non-reentrant.
func (c *Client) transition(ctx context.Context, path string, from, to Phase, mut func(*Breadcrumb) error) error {
	return c.withLifecycleLock(ctx, "transition", func() error {
		return c.transitionLocked(path, from, to, mut)
	})
}

// transitionLocked is transition's core for a caller already holding the lock.
func (c *Client) transitionLocked(path string, from, to Phase, mut func(*Breadcrumb) error) error {
	err := c.transitionOnce(path, from, to, mut)
	if !errors.Is(err, errRecordRevisionMismatch) {
		return err
	}
	slog.Warn("A session record changed underneath a phase transition; re-reading and retrying once.",
		"path", path, "from", string(from), "to", string(to))
	return c.transitionOnce(path, from, to, mut)
}

// transitionOnce is one read-decide-write attempt. It performs no retry, so
// the retry policy lives in exactly one place above it.
func (c *Client) transitionOnce(path string, from, to Phase, mut func(*Breadcrumb) error) error {
	if !to.valid() {
		return fmt.Errorf("refusing to write unknown phase %q to %s", string(to), termsafe.QuotePath(path))
	}
	// READ AND WRITE MUST NAME THE SAME FILE. The write below addresses the
	// record as sessionsDir + basename, so a path that merely CONTAINS the
	// sessions dir — a subdirectory entry, a symlink resolving in — would be
	// read from one file and written over a different one that happens to share
	// a basename. loadBreadcrumbRecord's containment check does not settle that;
	// only the parent directory does. Callers should hand this a path that came
	// out of resolveBreadcrumbMember; this is the backstop for the ones that
	// build it another way.
	if err := c.assertDirectSessionsDirEntry(path); err != nil {
		return err
	}
	bc, _, err := loadBreadcrumbRecord(path, c.sessionsDir)
	if err != nil {
		return err
	}
	if bc.Version != breadcrumbVersion {
		// Debug, not Error: the refusal is returned, and the caller decides
		// whether it is a failure — a teardown park converts the legacy record
		// instead (forgectl#696), and logging an ERROR first would misreport a
		// park that succeeded.
		slog.Debug("Refusing a phase transition on a record with no version.",
			"path", path, "to", string(to))
		return fmt.Errorf("%s: %w", termsafe.QuotePath(path), errLegacyRecordNoTransition)
	}
	if from != anyPhase && bc.Phase != from {
		slog.Error("Refusing a phase transition: the record is not in the expected phase.",
			"path", path, "found", string(bc.Phase), "expected", string(from), "to", string(to))
		return fmt.Errorf("session record %s is in phase %q, not %q; nothing was changed — see 'forgectl pr repair'",
			termsafe.QuotePath(path), string(bc.Phase), string(from))
	}
	expect := bc.Revision
	next := bc
	if mut != nil {
		if err := mut(&next); err != nil {
			return err
		}
	}
	next.Phase = to
	next.Revision = expect + 1
	// The record is validated on the way OUT here — unlike writeBreadcrumbFS,
	// which deliberately does not, so tests can stage forged files. A
	// transition composes a record from one this build already accepted plus a
	// mutation it wrote itself, so a rejection is a bug in the caller and must
	// never reach disk.
	if err := validateBreadcrumbRecord(next); err != nil {
		return fmt.Errorf("refusing to write an invalid %s record for %s: %w",
			string(to), termsafe.QuotePath(path), err)
	}
	data, err := encodeBreadcrumb(next)
	if err != nil {
		return err
	}
	if err := writeRecordAtomic(c.fs, c.sessionsDir, filepath.Base(path), data, expect); err != nil {
		return err
	}
	slog.Debug("Moved a session record to its next phase.",
		"path", path, "from", string(bc.Phase), "to", string(to), "revision", next.Revision)
	return nil
}

// assertDirectSessionsDirEntry refuses any path that is not a direct child of
// the canonical session directory.
//
// It compares RESOLVED parents, not the lexical string, so a symlinked sessions
// dir keeps working and a symlink pointing into the dir from a subdirectory
// cannot pass by spelling. The record itself is deliberately NOT resolved: an
// in-directory symlink is refused here rather than followed, because following
// it is what would let the write land somewhere the read never looked.
func (c *Client) assertDirectSessionsDirEntry(path string) error {
	canonicalDir, err := filepath.EvalSymlinks(c.sessionsDir)
	if err != nil {
		return fmt.Errorf("resolve pr sessions dir %s: %w", termsafe.QuotePath(c.sessionsDir), err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("resolve the directory holding %s: %w", termsafe.QuotePath(path), termsafe.Error(err))
	}
	if parent != canonicalDir {
		slog.Error("Refusing a record write: the record is not a direct entry of the pr session directory.",
			"path", path, "parent", parent, "sessionsDir", canonicalDir)
		return fmt.Errorf("session record %s does not sit directly in the pr session directory; refusing to write it",
			termsafe.QuotePath(path))
	}
	return nil
}

// markNeedsRepair parks the record at path in needs-repair with the reason
// written at the throw site — the state a transition enters when it could not
// prove its own outcome. It accepts any current phase by design.
//
// at is what the caller knows about where the review is. When it names
// herdr-core its identity replaces the record's, and an empty one there says
// the launch proved it started nothing. The zero value leaves the record's
// identity alone.
func (c *Client) markNeedsRepair(ctx context.Context, path, reason string, at reviewAt) error {
	return c.withLifecycleLock(ctx, "repair-mark", func() error {
		return c.markNeedsRepairLocked(path, reason, at)
	})
}

// markNeedsRepairLocked is markNeedsRepair's core for a lock holder.
func (c *Client) markNeedsRepairLocked(path, reason string, at reviewAt) error {
	return c.transitionLocked(path, anyPhase, PhaseNeedsRepair, func(bc *Breadcrumb) error {
		bc.RepairReason = breadcrumbText(reason)
		if at.terminalHost != "" && at.terminalHost == bc.TerminalHost {
			bc.WindowID = at.id
		}
		// A herdr-core record keeps its identity: without it the next teardown
		// would have nothing to look for, read the review as gone, and remove the
		// record and workspace of one that is still running. tmux finds a window by
		// name, and older builds refuse a parked tmux record that holds an id.
		if bc.TerminalHost == "" {
			bc.WindowID = ""
		}
		return nil
	})
}
