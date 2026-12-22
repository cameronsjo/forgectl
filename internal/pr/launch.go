package pr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/sandbox"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// reviewPrompt seeds the inline (agent A) review. It is intentionally
// read-only in intent: the agent inspects and drafts, it never posts. Posting
// is gated exclusively by PostReview's human approval gate.
const reviewPrompt = "Review this pull request as a clean-room reviewer. " +
	"Inspect the diff and the checked-out tree, then report findings by severity " +
	"(Critical / Important / Nit) with file:line and a concrete fix. " +
	"Do NOT post, comment, merge, or push anything — output the review only."

// remoteReviewPrompt is reviewPrompt plus the exact gh commands the agent's
// allow-list permits (prGhReadCommands). Those rules are exact matches, so an
// agent left to guess a spelling — a bare `gh pr view`, a reordered flag —
// is refused every time; naming them is what keeps the review able to read
// the PR's metadata at all.
func remoteReviewPrompt(host string, ref Ref) string {
	cmds := prGhReadCommands(host, ref)
	return reviewPrompt + " To read the pull request's description, comments, diff, or checks, " +
		"run these gh commands exactly as written; no other gh invocation is permitted: `" +
		strings.Join(cmds, "`, `") + "`."
}

// Dispatch is the generation-qualified identity returned by one successful
// detached review launch. WindowID is opaque outside this package.
type Dispatch struct {
	Ref      Ref
	WindowID string
	// label is HostedReview.Label, the short form for messages.
	label string
}

// dispatchOf is the Dispatch for a review the host started or found.
func dispatchOf(ref Ref, review HostedReview) Dispatch {
	return Dispatch{Ref: ref, WindowID: review.ID, label: review.Label}
}

// localReviewPrompt seeds a local (offline) review — there is no PR to post
// to, so it directs findings to the writable escape-hatch dir (named
// explicitly, since that path is the one thing tying the prompt to the
// scoped Edit(//findingsDir/**) allowlist grant) instead of a PostReview
// approval gate.
//
// writesEnforced says whether the harness actually confines writes to
// findingsDir. Under agent A it does: the reviewer's allowlist (passed with
// --settings) grants exactly one Edit(//findingsDir/**) rule, the sandbox
// denies Bash writes to the workspace, and --add-dir is what makes that grant
// reachable at all — so the prompt may state the restriction as fact. Under
// Codex it does not: --add-dir adds a writable root ALONGSIDE an
// already-writable workspace, and approval_policy="never" removes the prompt
// that would otherwise surface a stray write. There the sentence is an
// instruction, not a control, and it says so. Asserting an enforcement that
// is not there is worse than asserting nothing — it invites a reader to trust
// prose as a boundary.
func localReviewPrompt(findingsDir string, writesEnforced bool) string {
	scope := "Write your findings to a file under " + findingsDir + ", and write " +
		"nothing anywhere else — nothing in this instruction restricts you, so treat " +
		"it as a requirement of the task."
	if writesEnforced {
		scope = "Write your findings to a file under " + findingsDir +
			" — the only directory you may write to."
	}
	return "Review the committed changes in this working tree as a clean-room " +
		"reviewer. Inspect the diff and the checked-out tree, then report your " +
		"findings by severity (Critical / Important / Nit, with file:line and a " +
		"concrete fix). " + scope + " Do NOT post, comment, merge, or push " +
		"anything, and do not attempt any network access — output the review only, " +
		"to that file."
}

// ReviewWindowName is the name of ref's review on its host, derived from
// ref's logical key (sessionkey.go) through the name codec (sessionname.go).
//
// It reads Ref.IsLocal() rather than the owner spelling, which is the whole of
// forgectl#218: the predecessor assembled "pr-<owner>-<repo>-<N>" from display
// parts, so a synthetic local session (owner "local", repo a short oid, number
// derived from that oid) and a genuine PR under a forge owner literally named
// "local" could spell one name — and tmux's first-match targeting then sent
// `pr attach` and `pr teardown` at whichever window it found first. Two
// different things now have two different keys, so they cannot share a name.
//
// It also retires the dot-to-hyphen rewrite the predecessor needed. tmux splits
// a target on "." as the window.pane separator, so a window named
// "pr-o-foo.bar-42" mis-resolved to window="pr-o-foo", pane="bar-42"; the
// rewrite fixed that at the cost of a real recollision between repos "a.b" and
// "a-b". The generated grammar excludes "." outright, and the digest is taken
// over the key rather than the display spelling, so both problems are gone
// rather than traded.
//
// It returns an error rather than a fallback name: a name with no key behind it
// is exactly the unbacked authority #218 removes, so every caller fails closed.
func ReviewWindowName(ref Ref) (string, error) {
	return refWindowName(ref, roleReview)
}

// shellWindowName is the name for the non-authoritative shell window `pr open`
// puts in the clean room. It is a distinct identity, not the review name with a
// suffix — the role lives in the digest, so it cannot be lost to truncation and
// a shell window can never be mistaken for the review it sits beside.
func shellWindowName(ref Ref) (string, error) {
	return refWindowName(ref, roleShell)
}

func refWindowName(ref Ref, role nameRole) (string, error) {
	key, err := sessionKeyForRef(ref)
	if err != nil {
		return "", fmt.Errorf("derive review session identity for %s: %w", ref.String(), err)
	}
	name, err := key.encodedName(key.label(), role)
	if err != nil {
		return "", fmt.Errorf("derive review window name for %s: %w", ref.String(), err)
	}
	return name, nil
}

// resolveReviewWindow finds ref's review on the host its record names, by its
// derived name and the identity the record holds.
//
// A nil error means the host still holds the review, live or finished.
// ErrReviewGone is the only error that means it does not. A host that answers
// with a state instead of an error is held to the same rule here.
//
// It adds NO deadline of its own: a caller under the lifecycle lock passes a
// ctx already bounded by its tmuxBudget (killReviewWindow, and `pr repair
// --adopt-window` through boundedTmux), so the bound covers the resolve AND
// whatever the caller does with the window as one unit. `pr attach` runs
// outside the lock and passes its own ctx. Two reviews with the name refuse
// with ErrReviewAmbiguous rather than resolving to either.
func (c *Client) resolveReviewWindow(ctx context.Context, ref Ref, at reviewAt) (HostedReview, error) {
	name, err := ReviewWindowName(ref)
	if err != nil {
		return HostedReview{}, err
	}
	if at.neverStarted() {
		return HostedReview{}, fmt.Errorf("%w: its record says it was never started", ErrReviewGone)
	}
	if at.unreadable() {
		return HostedReview{}, fmt.Errorf("%w: its recorded identity cannot be read", errReviewStateUnknown)
	}
	review, err := c.hostFor(at.terminalHost).Find(ctx, ReviewKey{Name: name, ID: at.id})
	if err != nil {
		return HostedReview{}, err
	}
	switch review.State {
	case StateLive, StateFinished:
		return review, nil
	case StateGone:
		return HostedReview{}, ErrReviewGone
	default:
		return HostedReview{}, errReviewStateUnknown
	}
}

// Launch dispatches the review agent for sess on the client's host. Agent A (InlineSeeded) runs `claude -p <reviewPrompt>`
// with the profile-resolved posture; agent B (BareTUIEscalation) is NOT YET
// WIRED and returns a clear error here rather than dispatching. Launch never
// posts a review — that is PostReview's job, behind the approval gate.
func (c *Client) Launch(ctx context.Context, sess Session, cfg config.Config) (Dispatch, error) {
	if sess.Workspace == "" {
		return Dispatch{}, fmt.Errorf("cannot launch: session has no workspace (dry-run?)")
	}
	// AUTHORITATIVE provenance guard. Prepare refuses the same pairing earlier
	// so nothing is fetched, but this is the one point EVERY route reaches —
	// including a Session reconstituted from a breadcrumb, which never re-enters
	// Prepare and whose provenance therefore arrives from disk.
	//
	// It re-applies EffectiveProvenance rather than trusting sess.Provenance as
	// handed over. Prepare and the breadcrumb loader both normalize already, so
	// this is redundant on every path that exists today — deliberately. This is
	// the last gate before an unconfined shell, and the cost of the redundancy
	// is one comparison against the cost of a future caller that builds a
	// Session literal and gets the declaration wrong.
	//
	// The refusal is placed before every launch-time effect below: no host
	// probe, no terminal, and no process. It does NOT clean up
	// the workspace or breadcrumb — those predate this call, and Claude,
	// `pr attach`, and `pr teardown` all still need them.
	if err := CheckAgentForReview(sess.Agent, EffectiveProvenance(sess.Ref, sess.Provenance)); err != nil {
		return Dispatch{}, err
	}
	// FindingsDir is deliberately NOT persisted (see Session), so loadSession
	// leaves it zero. A local dispatch on a reload would then pass --add-dir ""
	// and seed a prompt reading "…to a file under , and write nothing anywhere
	// else" — a silently misconfigured review rather than a failed one. Nothing
	// calls Launch on a reload today; this makes the future verb that does fail
	// loudly instead.
	//
	// It is also, incidentally, a SECOND independent barrier on the persistence
	// path: because FindingsDir is never persisted, this refuses every reloaded
	// local session regardless of provenance — including a canonical breadcrumb
	// that legitimately reloads as operator-authored, which the provenance gate
	// above would let through. A change that starts persisting FindingsDir
	// removes that barrier and leaves the gate above standing alone.
	if sess.Ref.IsLocal() && sess.FindingsDir == "" {
		return Dispatch{}, fmt.Errorf(
			"local review session %s has no findings directory: it is not persisted in the breadcrumb, "+
				"so a reloaded session cannot be dispatched — re-run `forgectl pr local`",
			sess.Ref.String(),
		)
	}
	// PHASE ORDER IS THE CRASH-SAFETY PROPERTY, and it is why the record write
	// brackets the dispatch rather than following it:
	//
	//	prepared --(fsynced)--> launching --> host starts it --> active
	//
	// A crash anywhere in that span leaves `launching`, which says exactly where
	// it died, and holds the identity the host was about to be asked for, which
	// is how the next command finds the review. The checks that can take seconds
	// run while it still says `prepared`: until the host has the review, a
	// teardown of a `launching` record finds none and reads it as gone. Writing
	// `active` first — or writing nothing until after the review exists — leaves
	// a record that cannot distinguish "nothing was ever started" from "a review
	// is running and nobody recorded it".
	target, err := c.host.Target(ctx)
	if err != nil {
		c.parkNeedsRepair(ctx, sess, "launch failed: "+err.Error())
		return Dispatch{}, err
	}
	sess.windowID, sess.terminalHost = target, c.terminalHost
	dispatch, err := c.dispatch(ctx, sess, cfg)
	if errors.Is(err, errLaunchNotRecorded) {
		// Nothing was started. Either another forgectl moved the record, and what
		// it says now is theirs, or the record cannot be written.
		return Dispatch{}, err
	}
	if err != nil {
		// Only a failed Start leaves a review that may be running. Every other
		// failure proves nothing was started, and the record says so by holding no
		// identity: the next teardown then has nothing to ask a host about.
		if !errors.Is(err, errReviewMayBeRunning) {
			sess.windowID = ""
		}
		c.parkNeedsRepair(ctx, sess, "launch failed: "+err.Error())
		return Dispatch{}, err
	}
	if err := c.completeLaunch(ctx, sess, dispatch); err != nil {
		return Dispatch{}, err
	}
	return dispatch, nil
}

// dispatch routes to the agent's launch path. Each path runs its own checks and
// then starts its review through startReview, the only caller of the host's
// Start, so no path can start one without recording `launching` first.
func (c *Client) dispatch(ctx context.Context, sess Session, cfg config.Config) (Dispatch, error) {
	switch path := LaunchPathFor(sess.Agent); path {
	case InlineSeeded:
		return c.launchInline(ctx, sess, cfg)
	case BareTUIEscalation:
		return Dispatch{}, fmt.Errorf("agent %q (bare-TUI escalation) is not yet wired", sess.Agent)
	case CodexExec:
		return c.launchCodex(ctx, sess, cfg)
	default:
		return Dispatch{}, fmt.Errorf("unknown launch path %v for agent %q", path, sess.Agent)
	}
}

// beginLaunch fsyncs `launching`, with the identity Target gave, before anything
// can be started. A session with
// no record path (a caller that built a Session literal, or a dry-run plan) has
// nothing to bracket and passes through.
func (c *Client) beginLaunch(ctx context.Context, sess Session) error {
	if sess.Path == "" {
		return nil
	}
	if err := c.transition(ctx, sess.Path, PhasePrepared, PhaseLaunching, func(bc *Breadcrumb) error {
		bc.TerminalHost, bc.WindowID = sess.terminalHost, sess.windowID
		return nil
	}); err != nil {
		slog.Error("Refusing to dispatch a review: the session record could not be moved to launching.",
			"ref", sess.Ref.String(), "path", sess.Path, "error", err)
		return fmt.Errorf("record the launch of %s before opening its %s: %w", sess.Ref.String(), sess.at().words().noun, err)
	}
	return nil
}

// errLaunchNotRecorded marks a launch that stopped because its record could not
// be moved to launching. The host was not asked for anything.
var errLaunchNotRecorded = errors.New("the launch was not recorded")

// startReview records `launching` and then asks the host to start spec, with
// nothing between the two.
func (c *Client) startReview(ctx context.Context, sess Session, spec ReviewSpec) (HostedReview, error) {
	if err := c.beginLaunch(ctx, sess); err != nil {
		return HostedReview{}, &hostError{errLaunchNotRecorded, err}
	}
	return c.host.Start(ctx, spec)
}

// startedNothing reports an error from startReview that proves no review runs.
func startedNothing(err error) bool {
	return errors.Is(err, ErrReviewNotStarted) || errors.Is(err, errLaunchNotRecorded)
}

// completeLaunch records the review that now exists. Both failures here are
// the dangerous ones — a real review with no record of it — so each parks the
// record in needs-repair with a reason naming the window or terminal. A
// herdr-core record also keeps the best identity there is.
func (c *Client) completeLaunch(ctx context.Context, sess Session, dispatch Dispatch) error {
	if sess.Path == "" {
		return nil
	}
	noun := sess.at().words().noun
	if !validWindowID(dispatch.WindowID) {
		reason := fmt.Sprintf("windowId failed validation: got %s", termsafe.QuotePath(dispatch.WindowID))
		slog.Error("A review was started but its identity is not one its host writes.",
			"ref", sess.Ref.String(), "path", sess.Path)
		c.parkNeedsRepair(ctx, sess, reason)
		return fmt.Errorf("review %s for %s was created but %s", noun, sess.Ref.String(), reason)
	}
	err := c.transition(ctx, sess.Path, PhaseLaunching, PhaseActive, func(bc *Breadcrumb) error {
		bc.WindowID = dispatch.WindowID
		return nil
	})
	if err == nil {
		return nil
	}
	reason := fmt.Sprintf("rename after %[1]s created: %[2]v; %[1]s %[3]s exists", noun, err, dispatch.windowLabel())
	slog.Error("A review is running but the session record could not be moved to active.",
		"ref", sess.Ref.String(), "path", sess.Path, noun, dispatch.windowLabel(), "error", err)
	sess.windowID = dispatch.WindowID
	c.parkNeedsRepair(ctx, sess, reason)
	return fmt.Errorf("review %s for %s was created but the record could not be updated: %w", noun, sess.Ref.String(), err)
}

// windowLabel names the dispatched window in a human message. It never becomes
// an operand: every action finds the window again by its derived name.
func (d Dispatch) windowLabel() string {
	if d.label == "" {
		return d.WindowID
	}
	return d.label
}

// parkNeedsRepair is best-effort by construction: it runs on a path that is
// already returning an error, and its own failure must not shadow that one.
// It is logged loudly instead, because a needs-repair write that did not land
// is the case where a clean room goes unrecorded.
func (c *Client) parkNeedsRepair(ctx context.Context, sess Session, reason string) {
	if sess.Path == "" {
		return
	}
	if err := c.markNeedsRepair(ctx, sess.Path, reason, sess.at()); err != nil {
		slog.Error("Failed to park a session record in needs-repair; its clean room may be unaccounted for.",
			"ref", sess.Ref.String(), "path", sess.Path, "reason", reason, "error", err)
	}
}

// CheckDispatchCapability refuses a review host that cannot start a review (for
// tmux, an unsupported or unidentifiable one) before a caller creates any
// review workspace or breadcrumb.
func (c *Client) CheckDispatchCapability(ctx context.Context) error {
	// The window env is resolved here too, so a config the dispatch would
	// refuse (a bad launch profile, a URL with credentials or a query string)
	// fails before any workspace or needs-repair record exists. Dispatch
	// resolves it again, and that later check stays the authoritative one.
	if _, err := c.resolveWindowEnv(); err != nil {
		return err
	}
	return c.host.Check(ctx)
}

// launchCodex dispatches `codex exec` under Codex's native sandbox. Remote PR
// reviews are read-only. Local reviews use workspace-write plus the dedicated
// findings directory as an additional writable root.
//
// This posture bounds WRITES and network egress, not command execution: the
// reviewer can run arbitrary shell and read the whole host filesystem. See
// CodexExec in agent.go for the measured delta against agent A's allowlist and
// why it is not closable from `codex exec` today.
//
// No MCP counterpart to launchInline's profile.StrictMCP is set here, and that
// is not an oversight: `codex exec --help` exposes no MCP flag at all, so there
// is no harness-boundary control to force.
//
// What bounds the exposure, stated exactly: CheckAgentForReview permits this
// path ONLY for ReviewProvenanceOperatorAuthored — a claim that exists solely
// because the operator passed `pr local --operator-authored`, and that survives
// reconstruction only in a canonical local breadcrumb. Nothing infers it.
//
// That is the whole of forgectl#232, and it replaced a weaker bound worth
// naming so it is not reintroduced. The predecessor rested on
// `sess.Ref.IsLocal()`, which proves PATH ownership, not COMMIT provenance —
// and PrepareLocal accepted a detached HEAD with only a warning. So an ordinary
// `gh pr checkout` of a third-party branch reached this path with the
// contributor's tree in it, repo-supplied MCP config included, and the thing
// holding it at Tier 2 was that the operator had selected the checkout
// deliberately rather than that the bytes were theirs.
//
// Revisit if Codex gains a strict-config flag, if the provenance requirement is
// relaxed anywhere, or if any signal other than the explicit assertion is ever
// allowed to produce operator-authored.
func (c *Client) launchCodex(ctx context.Context, sess Session, cfg config.Config) (Dispatch, error) {
	codexPath, err := launch.CodexPath(cfg.Launch.Defaults)
	if err != nil {
		return Dispatch{}, fmt.Errorf("resolve codex binary: %w", err)
	}
	resolved, err := launch.Resolve(cfg.Launch, sess.Workspace)
	if err != nil {
		return Dispatch{}, fmt.Errorf("resolve launch profile: %w", err)
	}
	profile := launch.Profile{
		Harness:        "codex",
		ApprovalPolicy: "never",
		Sandbox:        "read-only",
	}
	if resolved.Harness == "codex" {
		profile.Model = resolved.Model
	}
	// Same guard, same reason as launchInline's: this is the other clean-room
	// dispatch, and profile.Model lands in the identical argv neighbourhood
	// (`codex exec --sandbox read-only --model <value>`). Validate below only
	// rejects CLAUDE model ids on a Codex profile, so an option-like value
	// passes it untouched and the check would otherwise rest on clap refusing
	// `--model --flag` rather than swallowing it — which is exactly the
	// parser-behavior assumption the guard exists not to depend on.
	if err := sandbox.RejectOptionLike("reviewer model", profile.Model); err != nil {
		return Dispatch{}, err
	}
	// [pr] model/effort is deliberately NOT applied here, and its absence is
	// the correct behavior rather than an oversight. Both keys are Claude-side:
	// effort maps to --effort, which `codex exec` has no equivalent for, and a
	// model set for the Claude reviewer is a Claude id that would reach `codex
	// --model`. That is the exact cross-harness mispairing the resolved.Harness
	// guard above already refuses; honoring [pr] model here would reintroduce it
	// from a different direction.
	prompt := reviewPrompt
	if sess.Ref.IsLocal() {
		profile.Sandbox = "workspace-write"
		profile.AddDir = []string{sess.FindingsDir}
		// writesEnforced=false: Codex's --add-dir widens an already-writable
		// workspace rather than being the sole grant, so the findings-dir scope
		// is an instruction here, not a control.
		prompt = localReviewPrompt(sess.FindingsDir, false)
	}
	if err := profile.Validate(); err != nil {
		return Dispatch{}, fmt.Errorf("codex review profile invalid: %w", err)
	}
	codexArgs := launch.CodexExecArgs(profile, []string{prompt})
	if err := c.CheckDispatchCapability(ctx); err != nil {
		return Dispatch{}, err
	}
	name, err := ReviewWindowName(sess.Ref)
	if err != nil {
		return Dispatch{}, err
	}
	// Same environment as the Claude half — see the note there. Two reviewers
	// reaching the network by different paths would be a posture nobody chose.
	windowEnv, err := c.reviewWindowEnv(sess)
	if err != nil {
		return Dispatch{}, err
	}
	review, err := c.startReview(ctx, sess, ReviewSpec{
		Name: name, Target: sess.windowID, Dir: sess.Workspace, Env: windowEnv,
		Command: append([]string{codexPath}, codexArgs...),
	})
	if startedNothing(err) {
		return Dispatch{}, err
	}
	if err != nil {
		return Dispatch{}, &hostError{errReviewMayBeRunning, fmt.Errorf("open Codex review %s: %w", sess.at().words().noun, err)}
	}
	slog.Info("Successfully dispatched Codex clean-room review.",
		"ref", sess.Ref.String(), "window_id", review.Label, "window", name)
	return dispatchOf(sess.Ref, review), nil
}

// A same-name/different-key collision is NOT probed for before creating a
// window, and the reason is forgectl#237 plus the digest — not this file's own
// judgment, and not a claim that names stopped mattering.
//
// THE DIGEST IS LOAD-BEARING, and it is what makes this removal safe. The review
// window is found BY NAME on every use: a breadcrumb carries no native id (and
// one persisted across a tmux server restart would name a different window), so
// each act on an existing window goes through ResolveWindowExact, which scans
// `list-windows` and takes the FIRST window whose name matches under the
// session's id. Two logical sessions spelling one name would therefore still
// hand one of them the other's window. Nothing downstream would catch it. What
// stops it is upstream: the name's 160-bit digest is taken over the canonical
// key (sessionkey.go) with the role byte mixed in, so a collision requires a
// digest collision. Both the role byte and the digest width are load-bearing —
// do not shorten the digest, and do not let two roles share one name.
//
// WHAT #237 REMOVED IS NARROWER: tmux's own fuzzy `-t` resolution. Before #237 a
// name reached tmux as a `-t` operand, where tmux would match it by prefix or
// pattern against windows this code never listed — so a *near*-name, not just an
// identical one, could absorb a select or a kill. That is the hazard the
// pre-create refusal defended against, and it is the one that is now closed
// structurally: `new-window` mints its own `@N` and returns it, VerifyDispatched
// matches that generation-qualified identity, and ResolveWindowExact matches
// names by Go string equality rather than handing one to tmux. With fuzzy
// targeting gone and the digest separating keys, the pre-create probe bought a
// `list-windows` fork per launch — in a package whose targeting is deliberately
// built around not forking per ref (see WindowsLive in admission.go) — for a
// case the codec already makes unreachable.
//
// If a future change reverts #237 and lets a NAME reach a `-t` operand again,
// this refusal has to come back with it.

// launchInline composes the claude argv and starts it on the host, rooted at
// the workspace. It uses launch.ClaudePath/Resolve/BuilderArgs — never
// launch.Exec (which would replace this process).
func (c *Client) launchInline(ctx context.Context, sess Session, cfg config.Config) (Dispatch, error) {
	claudePath, err := launch.ClaudePath(cfg.Launch.Defaults)
	if err != nil {
		return Dispatch{}, fmt.Errorf("resolve claude binary: %w", err)
	}
	// Pin the binary to its physical path, once, and use that one path for
	// both the settings-acceptance check below and the review window's argv.
	// A native install's claude is a symlink into versions/<X> that an
	// auto-update re-points; checking through the link and then running it
	// would let the update land between the check and the run, so the check
	// would vouch for a binary the review never runs. argv[0] is the
	// resolved path: claude is the file the link names, not a launcher that
	// reads its own name.
	if claudePath, err = filepath.EvalSymlinks(claudePath); err != nil {
		return Dispatch{}, fmt.Errorf("resolve claude binary: %w", err)
	}
	// Clean-room review runs under a HARDENED posture regardless of the user's
	// ambient launch profile: never --allow-dangerously-skip-permissions, always
	// plan mode. Inheriting a permissive config (AllowDanger, a bypass permission
	// mode) would let the review agent ignore the deny-by-default allowlist
	// passed with --settings — the whole clean-room control. Force the safe
	// posture here.
	profile, err := launch.Resolve(cfg.Launch, sess.Workspace)
	if err != nil {
		return Dispatch{}, fmt.Errorf("resolve launch profile: %w", err)
	}
	profile.AllowDanger = false
	// The environment scrub the window pins (reviewEnvScrub) makes Claude Code
	// override this to default. Plan is still passed, so the posture does not
	// loosen if that override goes away; under -p, default refuses every tool
	// call the allow-list does not grant.
	profile.PermissionMode = "plan"
	// Refuse every DISCOVERED MCP configuration. The workspace is a third
	// party's checkout, and Claude Code spawns a discovered server's `command` +
	// `args` at session START, before the agent invokes any tool — so both
	// controls above sit downstream of the boundary an `.mcp.json` in the head
	// already crossed. quarantine.DefaultTargets renames that file aside as the
	// backstop; this is the control at the harness boundary, and unlike a
	// filename list it does not go stale when Claude Code learns a new config
	// path. Measured on 2.1.220: with the flag, a planted carrier did not spawn;
	// without it, the same carrier did.
	profile.StrictMCP = true
	// The resolved profile is the user's ambient launch config, which may well
	// be a Codex one — `harness = "codex"` in [launch.defaults] is exactly the
	// config the Codex work targets. This dispatch is `claude` regardless, and
	// BuilderArgs passes Model unconditionally, so a Codex model id would reach
	// `claude --model <that>`. Force the harness and re-derive the model.
	// launchCodex guards the mirror case (it adopts resolved.Model only when
	// the resolved harness is codex); this is the other half.
	//
	// Effort is re-derived alongside the model for the same reason it is in
	// launch.resolve: it is a property OF the model, so carrying a level
	// chosen under the old one across a model swap is the mispairing, not the
	// fix. A Codex profile's own [launch.defaults] effort is doubly wrong here
	// — Codex has no --effort, so any level set there was inert until this
	// forced harness switch made it reachable.
	if profile.Harness != "claude" {
		profile.Harness = "claude"
		profile.Model = launch.DefaultModelFor("claude")
		profile.Effort = launch.EffortForModel(profile.Model)
	}
	// Drop the operator's ambient add_dir. launch.Resolve returns
	// [launch.defaults].add_dir plus any project block matching the workspace,
	// and BuilderArgs emits --add-dir for each — so `add_dir = ["~/notes"]`
	// would hand the reviewer of a remote hostile head a root outside the clean
	// room, defeating the deny-by-default workspace scoping for those paths.
	// The local branch below re-adds exactly one entry, the findings dir.
	// launchCodex builds a fresh Profile and inherits none; this is the
	// inline half.
	profile.AddDir = nil

	// [pr] model/effort is its own posture, not a patch on the ambient one.
	// Setting model DISCARDS the ambient repo's effort and re-derives, because
	// filling only when empty would be a silent no-op: Effort is already
	// non-empty by the time this runs (launch.Resolve derives it), so an
	// ambient sonnet repo plus `[pr] model = "opus"` would ship
	// `--model opus --effort high` — the exact pairing this knob exists to
	// prevent.
	//
	// Note the sharper edge of the same rule: the discard covers an EXPLICIT
	// ambient effort too, not just a derived one. `[launch.defaults] effort =
	// "low"` plus `[pr] model = "opus"` and no `[pr] effort` reviews at
	// medium, dropping the operator's floor. That is the "own posture, not a
	// patch" design being consistent — a project-level model override in
	// launch.resolve re-derives the same way — and `[pr] effort` is the way to
	// pin a level that survives it.
	if cfg.Pr.Model != "" {
		profile.Model = cfg.Pr.Model
		profile.Effort = launch.EffortForModel(cfg.Pr.Model)
	}
	if cfg.Pr.Effort != "" {
		profile.Effort = cfg.Pr.Effort
	}

	// Guard the FINAL values, not just the [pr]-sourced ones. Both land as the
	// operands of --model and --effort in an argv whose neighbours are the
	// clean room's security flags, and a leading '-' there relies on the
	// parser swallowing the token as a value rather than reading it as a flag
	// in its own right. Which config layer supplied the value does not change
	// that, so guarding only the newest source would leave the ambient
	// [launch] half — reachable on every review where [pr] is unset, i.e. the
	// default — travelling the identical path unchecked.
	//
	// There is no shell anywhere below (exec.CommandContext with separate
	// args), so word-splitting and metacharacters are already off the table;
	// this closes the one residual.
	if err := sandbox.RejectOptionLike("reviewer model", profile.Model); err != nil {
		return Dispatch{}, err
	}
	if err := sandbox.RejectOptionLike("reviewer effort", profile.Effort); err != nil {
		return Dispatch{}, err
	}

	// Validate the assembled posture before dispatch. This path needs it more
	// than `forgectl launch` does, not less: a launch execs into the operator's
	// own terminal, so a value claude rejects prints its error where they are
	// looking. A review is dispatched into a DETACHED tmux window, where the
	// same rejection is an empty pane and no error anywhere — a silent failure
	// that reads as "the review is still thinking". launchCodex has validated
	// since it shipped; this is the inline half.
	if err := profile.Validate(); err != nil {
		return Dispatch{}, fmt.Errorf("clean-room review profile invalid: %w", err)
	}

	// Refuse before anything is dispatched when Claude Code's sandbox cannot
	// run here. The allow-list alone does not confine the reviewer: an
	// allowed read-only git command can write and then execute (forgectl#694),
	// and the sandbox is what denies that write. There is deliberately no
	// opt-out.
	if err := c.sandboxSupported(); err != nil {
		return Dispatch{}, fmt.Errorf("refusing to dispatch the Claude reviewer: %w", err)
	}

	var prompt, ghHost string
	var perms permissions
	if sess.Ref.IsLocal() {
		// Grant --add-dir for the escape-hatch findings dir. Without this, the
		// permission-scoped Edit(//<dir>/**) allowlist rule is moot — Claude Code
		// won't expose a path outside the launch cwd at all. It is also what
		// makes the dir writable inside the sandbox, where it is the only
		// writable root besides the claude-<uid> dir inside the review's
		// private temp directory.
		profile.AddDir = append(profile.AddDir, sess.FindingsDir)
		prompt = localReviewPrompt(sess.FindingsDir, true)
		if perms, err = localProfile(sess.FindingsDir); err != nil {
			return Dispatch{}, err
		}
	} else {
		host, _, err := c.prHost(sess.Ref)
		if err != nil {
			return Dispatch{}, err
		}
		ghHost = host
		prompt = remoteReviewPrompt(host, sess.Ref)
		if perms, err = remoteProfile(host, sess.Ref); err != nil {
			return Dispatch{}, err
		}
	}
	// Give the window a private, 0700 temp dir of its own (forgectl#907).
	// Claude Code's default one, claude-<uid> under the system temp dir, is
	// shared with every other session the operator runs, and its sandbox
	// leaves it writable, so a hostile review could plant files there for
	// another session to read, among them the copy of an inline --settings
	// document Claude Code keeps under a content hash (the reviewer's own
	// document is a file, so it gets no such copy; see below). Pointed here,
	// the reviewer's Bash gets the claude-<uid> dir inside this one as its
	// TMPDIR (measured on Linux, Claude Code 2.1.299). createReviewTmpDir keeps
	// that path within claudeTmpDirMax, past which 2.1.289 falls back to the
	// shared /tmp/claude-<uid>. The sandbox's write denies on the shared dirs
	// back that up (sharedClaudeTmpDirs). It is made before the settings
	// document, which checks no shared dir is a link holding it. The
	// dir outlives this call with the review and goes with
	// the workspace (teardownWorkspace); a refusal before the window opens
	// removes it, and the settings dir below, here. That removal names only
	// the dirs this call made, never an entry it merely found under a
	// matching name.
	tmpDir, err := createReviewTmpDir(sess.Workspace)
	if err != nil {
		return Dispatch{}, fmt.Errorf("refusing to dispatch the Claude reviewer: %w", err)
	}
	made := []string{tmpDir}
	windowOpening := false
	defer func() {
		if windowOpening {
			return
		}
		for _, dir := range made {
			if rerr := removeReviewSibling(dir); rerr != nil {
				slog.Warn("Failed to remove a review dir after a refused dispatch.", "dir", dir, "error", rerr)
			}
		}
	}()
	// The reviewer's whole configuration is this one document, and it loads
	// no settings source besides it (--setting-sources ""): the workspace is
	// the PR head, so any settings file in it is PR-authored, and Claude Code
	// merges settings arrays and runs hooks from every source it loads. See
	// reviewSettingSources.
	settingsJSON, err := reviewSettingsJSON(sess.Workspace, tmpDir, ghHost, perms)
	if err != nil {
		return Dispatch{}, err
	}
	// Refuse unless the installed claude will actually load that document.
	// One it rejects is dropped without a word in -p mode, and the reviewer
	// then runs with no sandbox, no permission rules, and hooks on — the
	// failure failIfUnavailable cannot see, because the block asking for it
	// was never loaded. See claudeAcceptsReviewSettings.
	//
	// The check runs under the environment the review window will carry.
	// With windowEnv the review inherits the environment forgectl resolved
	// rather than the tmux server's, which was fixed when the server started.
	// On a proxy-only network the server's copy is what made a review die at
	// its first request, and this file's own comment above names that failure
	// mode: an empty pane and no error anywhere. Resolving here rather than at
	// construction keeps a bad [proxy] launch_profile from failing `pr list`.
	// It also empties the gh token variables the review cannot need, and on a
	// host other than github.com pins GH_HOST (reviewWindowEnv, forgectl#673).
	windowEnv, err := c.reviewWindowEnv(sess)
	if err != nil {
		return Dispatch{}, err
	}
	// The same pin turns on Claude Code's subprocess environment scrub, so
	// an allowed `cat /proc/self/environ` cannot print the window's
	// credentials into the transcript (reviewEnvScrub).
	windowEnv = pinReviewClaudeEnv(windowEnv, tmpDir)
	// Pin every credential-store variable the denies followed, so the window
	// cannot inherit a different store from the tmux server
	// (reviewRelocationEnv). The unset ones are unset for real, below.
	relocSet, relocUnset := reviewRelocationEnv()
	windowEnv = pinEnv(windowEnv, relocSet, relocUnset)
	// On macOS, point gh at a CA bundle file, or its TLS checks fail under
	// Seatbelt (reviewCertEnv, forgectl#1253).
	certSet, certUnset := reviewCertEnv()
	windowEnv = pinEnv(windowEnv, certSet, certUnset)
	relocUnset = append(relocUnset, certUnset...)
	// The document goes to claude as a file forgectl writes 0400 in a 0500
	// dir of its own beside the workspace, outside CLAUDE_CODE_TMPDIR and
	// every other root the sandbox can write (writeReviewSettings). Passed inline,
	// Claude Code keeps a copy at claude-<uid>/claude-settings-<hash>.json,
	// inside the one dir the reviewer's Bash may write. That copy was
	// mounted read-only to it (measured on 2.1.296), but a file outside every
	// writable root leaves no copy to ask about: with it, no settings copy
	// appeared, and the reviewer's writes, replace and unlink of the file
	// all failed.
	settingsPath, settingsDir, err := writeReviewSettings(sess.Workspace, settingsJSON)
	if err != nil {
		return Dispatch{}, fmt.Errorf("refusing to dispatch the Claude reviewer: %w", err)
	}
	made = append(made, settingsDir)
	if err := claudeAcceptsReviewSettings(ctx, claudePath, settingsPath, windowEnv, relocUnset); err != nil {
		return Dispatch{}, fmt.Errorf("refusing to dispatch the Claude reviewer: %w", err)
	}
	claudeArgs := launch.BuilderArgs(profile, []string{
		"--setting-sources", reviewSettingSources,
		"--settings", settingsPath,
		"-p", prompt,
	})

	if err := c.CheckDispatchCapability(ctx); err != nil {
		return Dispatch{}, err
	}
	name, err := ReviewWindowName(sess.Ref)
	if err != nil {
		return Dispatch{}, err
	}
	// From here a window may exist even when the call below fails, and its
	// claude would be using tmpDir, so it stays for teardown to remove. Only
	// startedNothing proves otherwise.
	windowOpening = true
	review, err := c.startReview(ctx, sess, ReviewSpec{
		Name: name, Target: sess.windowID, Dir: sess.Workspace, Env: windowEnv, Unset: relocUnset, Keep: reviewProviderEnv,
		Command: append([]string{claudePath}, claudeArgs...),
	})
	if startedNothing(err) {
		windowOpening = false
		return Dispatch{}, err
	}
	if err != nil {
		return Dispatch{}, &hostError{errReviewMayBeRunning, fmt.Errorf("open review %s: %w", sess.at().words().noun, err)}
	}
	slog.Info("Successfully dispatched clean-room review.",
		"ref", sess.Ref.String(), "window_id", review.Label, "window", name)
	return dispatchOf(sess.Ref, review), nil
}

// PostReview posts review to the PR — but ONLY after the human approval gate
// passes. SECURITY INVARIANT: the `gh pr review` argv that follows is
// textually the sole reachable post path, and it is unreachable unless approve
// returns true. In headless / non-interactive mode the gate is not shown at
// all: the review is staged (returned as not-posted), never auto-posted.
// A review that carries a GitHub token shape is refused before either path,
// staging or the gate (scanReviewForTokens, forgectl#681).
//
// A local (offline) review session is refused outright: there is no PR to
// post to, and sess.Ref.Slug() for a local session resolves to the synthetic
// "local/<oid>" identity — posting against it would fire an unintended
// `gh pr review` network call, breaking the offline guarantee `pr local`
// exists to provide. Ref.IsLocal() catches a reload-reconstituted Session
// (e.g. from a future verb built on the loadSession pattern) because
// loadSession restores locality from the breadcrumb's local flag — but only
// for breadcrumbs written by this version FORWARD. A pre-#185 local
// breadcrumb has no local key and reloads NON-local; see the tripwire on the
// refusal below.
//
// It returns whether a post actually fired.
func (c *Client) PostReview(ctx context.Context, sess Session, review string, headless bool) (posted bool, err error) {
	// TRIPWIRE for a future caller. This refusal is reload-safe only for
	// breadcrumbs carrying the local flag (this version forward). A synthetic
	// session recorded before #185 reloads NON-local and would fall straight
	// through to the post path below — so IsLocal alone is not sufficient to
	// exclude synthetic sessions from a loadSession result.
	//
	// There is NO other persisted field that closes the gap. FindingsDir is
	// unpersisted for remote sessions too (see Prepare), so on any reload it is
	// empty for every session — Launch's guard above only works because it is
	// CONJUNCTIVE with IsLocal(), which is the exact bit a pre-#185 breadcrumb
	// lacks. Nor is the ref's shape a discriminator: owner "local" with a
	// short-oid repo is precisely what a real forge repo can spell, which is
	// the bug this change fixed.
	//
	// So a future verb that calls PostReview on a loadSession result cannot
	// distinguish a legacy synthetic session at all. The operational answer is
	// migration, not detection: tear down pre-#185 local sessions on upgrade.
	// PostReview has no such caller today, which is the only reason the window
	// is harmless.
	if sess.Ref.IsLocal() {
		return false, fmt.Errorf("cannot post a review for a local session %q: there is no PR to post to", sess.Ref.String())
	}
	// Before the gate, so a human is never asked to approve a post that
	// carries a token shape (forgectl#681), and before the headless return,
	// so a staged review carrying one is refused the same way rather than
	// staged silently for a later post. The refusal never echoes the match.
	if err := scanReviewForTokens(review); err != nil {
		slog.Warn("Refusing a drafted review that carries a GitHub token shape.", "ref", sess.Ref.String())
		return false, err
	}
	if headless || !c.isTTY() {
		slog.Info("Non-interactive/headless: staging review, not posting.", "ref", sess.Ref.String())
		return false, nil
	}

	approved, err := c.approve(review)
	if err != nil {
		return false, fmt.Errorf("approval gate: %w", err)
	}
	if !approved {
		slog.Info("Review post declined at approval gate.", "ref", sess.Ref.String())
		return false, nil
	}

	// --- Past this point, and ONLY past this point, a post argv reaches the
	// Runner. No other code path in this package invokes `gh pr review`. ---
	// Host explicit, as in viewPR: the post goes to the host the session was
	// prepared against, never to gh's default host (#413).
	host, run, err := c.prHost(sess.Ref)
	if err != nil {
		return false, err
	}
	if _, err := run.Run(ctx, "gh", "pr", "review", fmt.Sprintf("%d", sess.Ref.Number),
		"--repo", host+"/"+sess.Ref.Slug(), "--comment", "--body", review); err != nil {
		// Categorical (#658): gh's stderr is host-chosen text.
		slog.Error("Failed to post review.", "ref", sess.Ref.String(), "error", err)
		return false, termsafe.Categorical("post review: gh pr review failed", err)
	}
	slog.Info("Posted approved review.", "ref", sess.Ref.String())
	return true, nil
}

// confirmReview is the default human approval gate: it surfaces the drafted
// review and asks for an explicit yes/no. It requires a TTY (huh renders an
// interactive form); PostReview only calls it when isTTY reports true.
func confirmReview(review string, th theme.Theme) (bool, error) {
	ok := false
	err := confirmReviewForm(review, th, &ok).Run()
	return ok, err
}

// confirmReviewForm builds the form, split out so a test can feed it keys. It takes
// keymap.Cancel so Esc cancels it as Ctrl+C does.
func confirmReviewForm(review string, th theme.Theme, ok *bool) *huh.Form {
	return keymap.Suspendable(huh.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("Drafted review — approve before posting?").
				Description(review),
			huh.NewConfirm().
				Title("Post this review to the PR?").
				Affirmative("Post").
				Negative("Cancel").
				Value(ok),
		),
	)).WithKeyMap(keymap.Cancel()).WithTheme(th.Huh())
}
