package pr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/sandbox"
)

// findingsDirPrefix is the os.MkdirTemp prefix for the local review's
// escape-hatch dir — the ONE path outside the reviewed worktree the agent may
// write to.
const findingsDirPrefix = "forgectl-findings-"

// PrepareLocalOpts are the knobs for one PrepareLocal call. There is no
// Headless field: a local session has no PostReview path to gate, so it would
// be a no-op flag.
type PrepareLocalOpts struct {
	Agent  string
	DryRun bool
	// Provenance carries the operator's authorship DECLARATION — the only
	// source of positive provenance in the whole package. `pr local` is the one
	// route where the operator is in a position to know, and
	// `--operator-authored` is how they say so.
	//
	// The zero value is unknown, which is correct for every unasserted local
	// review: `pr local` reviews whatever the working tree currently holds, and
	// after `gh pr checkout` that is someone else's commit.
	Provenance ReviewProvenance

	// RecordPath names an already-reserved `preparing` record to complete,
	// exactly as PrepareOpts.RecordPath does for the remote path.
	RecordPath string

	// HeadOid is the already-resolved HEAD commit this review is pinned to,
	// as returned by ResolveLocalHead. When set, PrepareLocal uses it instead
	// of running its own `git rev-parse HEAD`.
	//
	// This exists so a reserving caller reads HEAD exactly ONCE. The
	// reservation is keyed on the Ref derived from the oid, and the record's
	// ref is never rewritten when recordPrepared completes it — so a second
	// read that saw a moved HEAD would leave the record naming commit A while
	// the workspace, the review name, and the tree the agent reviews were
	// all commit B. Teardown and repair both resolve the window from the
	// record's ref, so they would then target a window that does not exist.
	//
	// It is an optimisation of the read, NOT a channel for an arbitrary
	// commit: an unset value takes the original self-resolving path, and every
	// path guard still runs either way.
	HeadOid string
}

// PrepareLocal resolves the local HEAD of the repo at path, sandboxes it into
// a throwaway worktree, applies the same reversible clean-room controls as
// Prepare (quarantine + deny-by-default allowlist), and writes a breadcrumb —
// returning the Session. Unlike Prepare, there is no GitHub round-trip
// anywhere in this path: PrepareLocal never shells out to gh.
//
// On DryRun it resolves and returns the plan and creates NOTHING: no
// worktree, no window, no breadcrumb. The only Runner calls a dry-run makes
// are the two read-only, local-only `git rev-parse` calls.
func (c *Client) PrepareLocal(ctx context.Context, path string, opts PrepareLocalOpts) (Session, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return Session{}, fmt.Errorf("resolve path %q: %w", path, err)
	}
	if err := sandbox.RejectOptionLike("path", absPath); err != nil {
		return Session{}, err
	}
	if err := c.rejectCleanRoomPath(absPath); err != nil {
		return Session{}, err
	}
	slog.Debug("Preparing local clean-room review.", "path", absPath, "dryRun", opts.DryRun)

	headRef, err := gitenv.Run(ctx, c.run, gitenv.Local, "-C", absPath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return Session{}, fmt.Errorf("resolve local HEAD branch: %w", err)
	}
	// Read HEAD only when the caller has not already resolved it. A reserving
	// caller (ResolveLocalHead → Reserve → here) passes the oid its
	// reservation is keyed on, so the record, the workspace, and the window
	// name can never name different commits. See PrepareLocalOpts.HeadOid.
	headOid := opts.HeadOid
	if headOid == "" {
		headOid, err = gitenv.Run(ctx, c.run, gitenv.Local, "-C", absPath, "rev-parse", "HEAD")
		if err != nil {
			return Session{}, fmt.Errorf("resolve local HEAD commit: %w", err)
		}
	}

	ref := newLocalRef(headOid)

	// PROVENANCE GATE — forgectl#232. This replaced a slog.Warn that fired only
	// on a detached HEAD, which was the wrong predicate in both directions: a
	// detached HEAD can hold the operator's own commit, and an ATTACHED branch
	// can hold a contributor's (`gh pr checkout` on a same-repo PR leaves a
	// named branch, and a plain `git fetch && git switch` of someone's branch
	// leaves one too). Detachedness was a proxy for authorship, and a leaky one.
	//
	// So the gate reads the operator's declaration and nothing else. An
	// unasserted local review is unknown — refused for Codex, untouched for
	// Claude — whether HEAD is attached or not.
	//
	// ORDERING IS PINNED, and both halves matter. It sits AFTER the two
	// read-only `git rev-parse` probes so an unborn or invalid HEAD still
	// reports git's own error rather than having its diagnosis changed by an
	// unrelated flag. It sits BEFORE the sandbox, findings dir, allowlist, and
	// breadcrumb, so a refusal creates no state at all.
	provenance := EffectiveProvenance(ref, opts.Provenance)
	if err := CheckAgentForReview(opts.Agent, provenance); err != nil {
		return Session{}, err
	}

	// Refuse a credential store whose links cannot be denied here too, so a
	// dry run reports it. Codex does not use these denies.
	if LaunchPathFor(opts.Agent) != CodexExec {
		if _, err := reviewDeniedReads(""); err != nil {
			return Session{}, err
		}
	}

	sess := Session{
		Ref:        ref,
		HeadRef:    headRef,
		HeadOid:    headOid,
		Agent:      opts.Agent,
		CreatedAt:  time.Now().UTC(),
		DryRun:     opts.DryRun,
		Provenance: provenance,
	}

	if opts.DryRun {
		slog.Info("Dry-run: resolved local plan, creating nothing.", "ref", ref.String(), "head", headRef)
		return sess, nil
	}

	// headOid reaches git as a positional (worktree ref); guard before sandbox
	// does its own check, mirroring Prepare's ref guard.
	if err := sandbox.RejectOptionLike("ref", headOid); err != nil {
		return Session{}, err
	}

	// alwaysClone=false: a real local directory always takes Sandbox's worktree
	// path. Pinning to the resolved headOid (not "HEAD") snapshots exactly what
	// was measured above and deliberately excludes any uncommitted/staged
	// changes — this reviews committed changes only.
	workspace, err := c.sandboxAndQuarantine(ctx, absPath, headOid, false)
	if err != nil {
		return Session{}, err
	}
	sess.Workspace = workspace

	// The escape-hatch dir lives under the client's durable findings dir
	// (config.PrFindingsDir by default) rather than as a sibling of workspace
	// under the OS temp root: findings are the deliverable of a local review
	// and must outlive the disposable workspace, so an OS tmp sweep (or the
	// same-run teardown path) must never be able to take them with it. The
	// name still carries a fresh, unpredictable random suffix rather than a
	// deterministic/reusable one, which would invite a symlink-pre-plant
	// race — 0700 ownership on the parent dir closes the rest of that gap
	// (a world-writable sticky tmp dir has no such protection).
	if err := os.MkdirAll(c.findingsDir, 0o700); err != nil {
		_ = sandbox.Teardown(ctx, c.run, workspace)
		slog.Error("Failed to create findings root dir.", "dir", c.findingsDir, "error", err)
		return Session{}, fmt.Errorf("create findings root dir: %w", err)
	}
	findingsDir, err := os.MkdirTemp(c.findingsDir, findingsDirPrefix)
	if err != nil {
		// best-effort: don't let cleanup's own error shadow the error already being returned
		_ = sandbox.Teardown(ctx, c.run, workspace)
		slog.Error("Failed to create findings directory.", "workspace", workspace, "prefix", findingsDirPrefix, "error", err)
		return Session{}, fmt.Errorf("create findings dir: %w", err)
	}
	sess.FindingsDir = findingsDir

	// Nothing is written into the workspace for any reviewer. The Claude
	// reviewer's whole profile goes to it at dispatch as a settings file in
	// a sealed settings dir beside the workspace, outside the reviewer's
	// private temp dir (writeReviewSettings); Codex gets its posture from its
	// own flags (launchCodex) and receives no settings document at all.

	bc := Breadcrumb{
		Workspace:  workspace,
		Ref:        ref.String(),
		Agent:      opts.Agent,
		CreatedAt:  sess.CreatedAt,
		Local:      true,
		Provenance: provenance.persisted(),
		Version:    breadcrumbVersion,
		Phase:      PhasePrepared,
		Revision:   1,

		TerminalHost: terminalHostHc,
	}
	bcPath, createdAt, err := c.recordPrepared(ctx, ref, bc, opts.RecordPath)
	if err != nil {
		c.teardownLocalArtifacts(ctx, workspace, findingsDir)
		return Session{}, err
	}
	sess.Path = bcPath
	sess.CreatedAt = createdAt

	// The owner marker is written only now that the record exists
	// (forgectl#558): a marker naming a record that is not there yet reads as
	// stale, and a cleanup in that window would remove this dir. Until the
	// marker is published the dir is unmarked, which cleanup refuses. The
	// publish is atomic (writeFindingsMarker), so a failed or interrupted
	// write leaves the dir unmarked, never holding an empty or partial marker
	// that would read as stale. That is why a failure is logged rather than
	// fatal: the review itself is unaffected, and the dir errs toward being
	// kept.
	if err := c.writeFindingsMarker(findingsDir, bcPath); err != nil {
		slog.Warn("Could not write the findings dir's owner marker; `pr findings cleanup` will refuse this dir.",
			"findings", findingsDir, "error", err)
	}

	slog.Info("Successfully prepared local clean-room review.", "ref", ref.String(), "workspace", workspace, "findings", findingsDir)
	return sess, nil
}

// rejectCleanRoomPath refuses a `pr local` path that points into a forgectl
// clean-room workspace.
//
// `pr local` exists to review the operator's OWN tree, and that premise is what
// justifies keeping the unconfinable Codex reviewer available there. But the
// verb takes an arbitrary path with no provenance test, so without this guard
// the refusal of `--agent codex` on a remote head is a speed bump rather than a
// boundary: run `forgectl pr <ref>` (which is allowed — it dispatches Claude),
// then point `pr local --agent codex` at the workspace that now holds the
// third party's head. Same hostile diff, same unconfined reviewer, one extra
// command.
//
// Two independent checks, because each covers the other's blind spot:
//
//  1. The LIVE BREADCRUMB SET — every Workspace this client has recorded in
//     sessionsDir. This is the authoritative half and, critically, it is
//     $TMPDIR-independent: os.TempDir() reads $TMPDIR at CALL time, so a
//     workspace created under one $TMPDIR and attacked under another
//     (`TMPDIR=/tmp forgectl pr local /var/folders/…/forgectl-workflow-abc`)
//     slips past any temp-root comparison. The recorded absolute path does not
//     move.
//  2. The PREFIX SCAN — under the current temp root AND carrying the sandbox
//     prefix. This is the belt: it still catches a workspace whose breadcrumb
//     was deleted, or one left by a different forgectl invocation with its
//     own sessions dir. Unlike validateWorkspace (identity only, via the
//     sandbox prefix — see breadcrumb.go), this scan also bounds at the
//     current temp root; that's fine here, since this check only ever
//     REFUSES a path, and refusing less under a stale $TMPDIR is covered by
//     check 1 above.
//
// A breadcrumb that fails to load is skipped rather than fatal, matching List:
// one corrupt file must not make every local review unreviewable. The prefix
// scan still applies in that case.
func (c *Client) rejectCleanRoomPath(absPath string) error {
	real := absPath
	if r, err := filepath.EvalSymlinks(absPath); err == nil {
		real = r
	}
	real = filepath.Clean(real)

	if ws, ok := c.recordedWorkspaceFor(real); ok {
		return cleanRoomError(absPath, ws)
	}

	// Belt: prefix scan, bounded at the temp root so a $TMPDIR whose own path
	// happens to contain a "forgectl-*" component does not reject everything
	// under it. Workspaces are made in reviewWorkspaceRoot, which is the
	// parent of the temp root when that is Claude Code's shared claude-<uid>
	// dir, so that root is scanned too.
	roots := []string{osTempDir()}
	if root, err := reviewWorkspaceRoot(); err == nil {
		roots = append(roots, root)
	}
	for _, tempRoot := range roots {
		tempRoot = filepath.Clean(tempRoot)
		if r, err := filepath.EvalSymlinks(tempRoot); err == nil {
			tempRoot = r
		}
		if !sandbox.WithinWorkspace(tempRoot, real) {
			continue
		}
		for dir := real; dir != tempRoot; dir = filepath.Dir(dir) {
			if strings.HasPrefix(filepath.Base(dir), sandboxPrefix) {
				return cleanRoomError(absPath, dir)
			}
			if parent := filepath.Dir(dir); parent == dir {
				break
			}
		}
	}
	return nil
}

// recordedWorkspaceFor reports the recorded clean-room workspace that contains
// real, if any. Comparison is on resolved absolute paths, so it holds across a
// $TMPDIR change.
//
// It deliberately does NOT go through List/loadBreadcrumb. That path runs
// validateBreadcrumb, whose workspace check used to require the recorded
// directory to sit under osTempDir() — which reads $TMPDIR at call time — so
// under a $TMPDIR change List() would skip every breadcrumb and the
// authoritative half would see nothing. That dependency (which also blinded
// `pr list`, `pr teardown`, and `pr cleanup` after a $TMPDIR change) is gone:
// validateWorkspace no longer compares against the current temp root, only
// the recorded sandbox prefix. This function still bypasses List/loadBreadcrumb
// on its own merits — it needs the recorded string even when the workspace no
// longer exists on disk (loadBreadcrumb's Stat would reject it), and going
// straight to the breadcrumb set avoids paying content-schema validation for a
// comparison that only ever refuses, never acts.
//
// Reading with the LOCATION guard but not the workspace-schema guard is safe
// for this use: the recorded string is only ever compared against a candidate
// path in order to REFUSE. It never becomes an argv, and a broader view here
// can only refuse more, never act on more.
//
// Do not route this through decodeBreadcrumbRecord: the strict decoder rejects
// a record from a newer forgectl, and skipping it here would ALLOW its
// workspace. TestPrepareLocal_RefusesCleanRoomFromRecordStrictDecoderRejects
// pins that. repair.go's refFromRawRecord is the other tolerant reader, kept
// tolerant for the same reason.
func (c *Client) recordedWorkspaceFor(real string) (string, bool) {
	entries, err := os.ReadDir(c.sessionsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("Could not read session breadcrumbs while vetting a local review path.", "error", err)
		}
		return "", false
	}
	for _, e := range entries {
		// Only a regular file can be a record forgectl wrote; a FIFO named like
		// one would block a plain read forever (forgectl#621), so it is skipped
		// before any open, as listLocked does, and the read itself goes
		// through the one FIFO-safe record reader.
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" || !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(c.sessionsDir, e.Name())
		if !sandbox.WithinWorkspace(c.sessionsDir, path) {
			continue // same location guard loadBreadcrumb applies first
		}
		data, err := readRecordFile(path)
		if err != nil {
			continue
		}
		var bc Breadcrumb
		if err := json.Unmarshal(data, &bc); err != nil || bc.Workspace == "" {
			continue
		}
		ws := filepath.Clean(bc.Workspace)
		if r, err := filepath.EvalSymlinks(ws); err == nil {
			ws = r
		}
		if real == ws || sandbox.WithinWorkspace(ws, real) {
			return ws, true
		}
	}
	return "", false
}

func cleanRoomError(absPath, workspace string) error {
	return fmt.Errorf(
		"refusing to review %q: it is inside a forgectl clean-room workspace (%q), which holds content fetched from somewhere else. "+
			"`pr local` reviews your own working tree — point it at your repo, not at a review sandbox",
		absPath, workspace,
	)
}

// teardownLocalArtifacts is PrepareLocal's failure-path cleanup: best-effort
// removal of both workspace and findingsDir. Best-effort because a caller of
// this always already has a primary error to return — neither cleanup call's
// own error should shadow it.
func (c *Client) teardownLocalArtifacts(ctx context.Context, workspace, findingsDir string) {
	_ = sandbox.Teardown(ctx, c.run, workspace)
	if err := c.removeOwnFindingsDir(findingsDir); err != nil {
		slog.Warn("Could not remove the findings dir of a failed local review.", "findings", findingsDir, "error", safeErrString(err))
	}
}

// removeOwnFindingsDir removes findingsDir, the dir PrepareLocal just made
// under the store, through a handle on the store rather than by path
// (forgectl#685, the #644 defect class). It refuses anything that is not a
// findings dir directly under the store, so no spelling of findingsDir can
// reach outside it, and os.Root unlinks a final-component symlink rather than
// following it.
func (c *Client) removeOwnFindingsDir(findingsDir string) error {
	if !isFindingsStoreChild(c.findingsDir, findingsDir) {
		return errors.New("not a findings dir directly under the findings store; left in place")
	}
	store, err := c.openFindingsStore()
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	return store.RemoveAll(filepath.Base(filepath.Clean(findingsDir)))
}

// unparseableHexSentinel is the fallback Number for newLocalRef when hexPart
// fails to parse or parses to zero. hexPart is at most 6 hex digits, so any
// successful parse is in [0, 0xFFFFFF]; this sentinel sits strictly above
// that range so it can never collide with a legitimately parsed value (e.g.
// an oid prefix "000001" parses to 1 — a fixed sentinel of 1 would collide
// with that).
const unparseableHexSentinel = 0x1000000

// newLocalRef is the ONLY constructor that may produce a local Ref — the one
// place Ref.local is set. It builds the identity in-process from a local git
// oid, so nothing external reaches it, and that is what makes locality
// unforgeable: no parsed string sets the flag, whatever owner it spells.
//
// It builds a synthetic Ref identity from a local HEAD oid: Owner is
// localOwnerSentinel (a display value — see its doc in ref.go), Repo is a
// 7-char short oid, and Number is derived from the oid's first 6 hex chars
// (always positive — parseNumber rejects Number<=0, so a fixed 0 sentinel
// would fail breadcrumb reload). Every component stays inside Ref's existing
// validated charset, so ref.String() round-trips through ParseRef exactly like
// a real PR ref does; the flag itself round-trips separately, as the
// breadcrumb's Local field. Deriving Number from the oid also keeps
// concurrent review names (pr-<owner>-<N>) distinct per commit
// under review.
func newLocalRef(oid string) Ref {
	hexPart := truncate(oid, 6)
	n, err := strconv.ParseInt(hexPart, 16, 64)
	if err != nil || n <= 0 {
		n = unparseableHexSentinel
	}
	return Ref{Owner: localOwnerSentinel, Repo: truncate(oid, 7), Number: int(n), local: true}
}

// truncate returns s cut to at most n bytes.
func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
