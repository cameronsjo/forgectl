package pr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/cameronsjo/forgectl/internal/tmux"
)

// tmuxHost is the ReviewHost earlier versions ran reviews on, one window of one
// tmux session each. forgectl starts nothing here any more: every client it
// builds passes another host in, and this one only finds and ends the reviews
// an older forgectl started. The starting half stays for this package's tests,
// which drive the review lifecycle through it, until tmux goes altogether.
//
// Nothing else in this package's production code calls tmux; client.go only
// builds this.
type tmuxHost struct {
	client *tmux.Client
	// session is the review session's name as tmux stores it
	// (tmux.StoredSessionName), because rows are compared against it.
	session string
}

// Check refuses unsupported or unidentifiable tmux.
func (h *tmuxHost) Check(ctx context.Context) error {
	_, err := h.client.CheckGenerationCapability(ctx)
	return err
}

// Target records nothing: a tmux review is found again by its window's name.
func (h *tmuxHost) Target(context.Context) (string, error) { return "", nil }

// Start opens the review's window. tmux can set a variable for a window but
// not unset one, so Unset is done by wrapping the command (unsetEnvCommand).
func (h *tmuxHost) Start(ctx context.Context, spec ReviewSpec) (HostedReview, error) {
	session, err := h.ensureSession(ctx)
	if err != nil {
		return HostedReview{}, &hostError{verdict: ErrReviewNotStarted, cause: err}
	}
	command, err := unsetEnvCommand(spec.Unset, spec.Command)
	if err != nil {
		// Only the Claude reviewer unsets anything.
		return HostedReview{}, &hostError{
			verdict: ErrReviewNotStarted,
			cause:   fmt.Errorf("refusing to dispatch the Claude reviewer: %w", err),
		}
	}
	slog.Debug("Preparing to open a review window.",
		"session_id", session.ID, "window", spec.Name, "workspace", spec.Dir)
	window, err := h.client.NewWindowWithEnv(ctx, session, spec.Name, spec.Dir, spec.Env, command...)
	if err != nil {
		return HostedReview{}, err
	}
	return tmuxReview(window), nil
}

// OpenShell opens a window running the default shell. The review session
// should already exist, so ensureSession is a cheap exact lookup in the common
// case and a safety net if the session was killed.
func (h *tmuxHost) OpenShell(ctx context.Context, name, dir string) error {
	session, err := h.ensureSession(ctx)
	if err != nil {
		return err
	}
	_, err = h.client.NewWindow(ctx, session, name, dir)
	return err
}

// List reads list-windows once and keeps the review session's rows.
//
// ListWindows is the SOLE discriminator, deliberately. It lists every window's
// session verbatim, so the filter is an exact string comparison. has-session
// and display-message -t go through tmux's own `-t` resolution (exact, then
// fnmatch, then PREFIX), which reports a sibling session as a match and hides
// a transport failure as "session absent".
//
// known is not used: a tmux record is matched by window name whatever server
// it was written under.
func (h *tmuxHost) List(ctx context.Context, _ []ReviewKey) ([]HostedReview, error) {
	windows, err := h.client.ListWindows(ctx)
	if err != nil {
		return nil, tmuxVerdict(err, nil)
	}
	reviews := make([]HostedReview, 0, len(windows))
	for _, w := range windows {
		if w.Session == h.session {
			reviews = append(reviews, HostedReview{
				ID:    tmuxWindowID(w.ServerPID, w.ServerStart, w.ID),
				Name:  w.Name,
				State: StateLive,
				Label: w.ID,
			})
		}
	}
	return reviews, nil
}

// Find resolves the window by exact name under the review session's native id.
//
// Resolution happens on use rather than from the recorded identity, so key.ID
// is not used: an id persisted across a tmux server restart would name a
// different window. What the record supplies is the NAME to look for; the
// identity is rebuilt from the live server every time.
func (h *tmuxHost) Find(ctx context.Context, key ReviewKey) (HostedReview, error) {
	session, err := h.client.ResolveSessionExact(ctx, h.session)
	if err != nil {
		return HostedReview{}, tmuxVerdict(
			fmt.Errorf("resolve review session %q: %w", h.session, err), windowConfirmedAbsent)
	}
	window, err := h.client.ResolveWindowExact(ctx, session, key.Name)
	if err != nil {
		return HostedReview{}, tmuxVerdict(err, windowConfirmedAbsent)
	}
	return tmuxReview(window), nil
}

// Focus makes the review's window current in its session.
func (h *tmuxHost) Focus(ctx context.Context, review HostedReview) error {
	window, err := tmuxWindow(review)
	if err != nil {
		return err
	}
	slog.Debug("Attaching to review window.",
		"window_id", window.ID, "session_id", window.SessionID, "name", window.Name)
	return tmuxVerdict(h.client.SelectWindow(ctx, window), windowConfirmedAbsent)
}

// End kills the review's window, which tmux revalidates first.
func (h *tmuxHost) End(ctx context.Context, review HostedReview) error {
	window, err := tmuxWindow(review)
	if err != nil {
		return err
	}
	return tmuxVerdict(h.client.KillWindow(ctx, window), windowGoneAtKill)
}

// ensureSession resolves the review session by exact name, creating it if it
// does not exist, and returns its generation-qualified identity.
//
// The name never reaches a `-t` operand — every window command targets the
// returned native id. The predecessor here built `=forgectl:` by hand and
// relied on that spelling being exactly right; the "=" alone was not enough
// (see internal/tmux/target.go for the measured resolution table), and getting
// it wrong deposited review windows into whatever session prefix-matched.
func (h *tmuxHost) ensureSession(ctx context.Context) (tmux.SessionIdentity, error) {
	session, err := h.client.EnsureSession(ctx, h.session, "")
	if err != nil {
		return tmux.SessionIdentity{}, fmt.Errorf("resolve review session %q: %w", h.session, err)
	}
	return session, nil
}

// tmuxVerdict files a tmux error under the verdict callers act on. gone says
// which errors are a confirmed absence for the call that failed; nil means
// none are. An error with no verdict is returned as it came, which every
// caller reads as "could not tell".
func tmuxVerdict(err error, gone func(error) bool) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, tmux.ErrAmbiguousWindow):
		return &hostError{verdict: ErrReviewAmbiguous, cause: err}
	case gone != nil && gone(err):
		return &hostError{verdict: ErrReviewGone, cause: err}
	case errors.Is(err, tmux.ErrServerExited):
		return &hostError{verdict: ErrReviewHostExited, cause: err}
	default:
		return err
	}
}

// windowGoneAtKill reports whether a KillWindow failure means the resolved
// window is gone: a clean listing without it (windowConfirmedAbsent), tmux's
// exact "can't find window" answer to the kill of the id just revalidated,
// confirmed by a re-read showing the same server generation (ErrObjectGone,
// forgectl#746), or a generation change — the socket now
// answers from a different server, and the old one's windows are gone or
// unreachable. "Unreachable" is the blind spot: an old server whose socket was
// unlinked and replaced keeps its windows running where no command can reach
// them, which the resolve step's ErrSessionNotFound shares. Anything else — an
// unreadable list, a pin mismatch (ErrSelectorChanged), a reparented window
// (ErrWrongParent), kill-window itself failing for another reason — leaves the
// window possibly live (forgectl#702).
func windowGoneAtKill(err error) bool {
	return windowConfirmedAbsent(err) || errors.Is(err, tmux.ErrGenerationChanged)
}

// windowConfirmedAbsent reports whether a resolve failure is a clean answer
// that the review window does not exist, as opposed to a failure to find out.
// Only two verdicts qualify, and both come from a listing the selected server
// returned without error (an absent server lists as empty, which surfaces as
// ErrSessionNotFound): no session carries the review session's exact name, or
// that session holds no window with the review's exact name. Everything else —
// ErrServerUnreadable, ErrUnpinnedCommand, ErrNoServer, a parse failure, a
// malformed id — is not an answer, so it must never read as "already gone".
func windowConfirmedAbsent(err error) bool {
	return errors.Is(err, tmux.ErrSessionNotFound) || errors.Is(err, tmux.ErrObjectGone)
}

// tmuxReview is the review in an already validated window.
func tmuxReview(window tmux.WindowIdentity) HostedReview {
	return HostedReview{
		ID:     tmuxWindowID(window.Generation.PID, window.Generation.StartTime, window.ID),
		Name:   window.Name,
		State:  StateLive,
		Label:  window.ID,
		Handle: window,
	}
}

// tmuxWindow is the window behind a review Find or Start returned.
func tmuxWindow(review HostedReview) (tmux.WindowIdentity, error) {
	window, ok := review.Handle.(tmux.WindowIdentity)
	if !ok {
		return tmux.WindowIdentity{}, fmt.Errorf("review %q carries no tmux window identity", review.Name)
	}
	return window, nil
}

// tmuxWindowID is the identity a record stores for a tmux review: server pid,
// server start time and native window id "@N", joined by tmux.FieldSep. It is
// the one place that spells it, so an id captured at launch and one rebuilt
// from a list-windows row cannot drift apart.
func tmuxWindowID(pid, start, window string) string {
	return strings.Join([]string{pid, start, window}, tmux.FieldSep)
}

// widestTmuxWindowID is the longest id tmuxWindowID writes: a tmux server pid
// and start time and a window id, each at most a decimal int64.
var widestTmuxWindowID = tmuxWindowID(
	strconv.Itoa(math.MaxInt64), strconv.Itoa(math.MaxInt64), "@"+strconv.Itoa(math.MaxInt64))

// validTmuxWindowID accepts exactly the spelling tmuxWindowID produces: three
// non-empty fields joined by tmux.FieldSep, the first two numeric and the third
// a native window id "@N". A bare "@N" is refused because it names a different
// window after a server restart.
func validTmuxWindowID(id string) bool {
	parts := strings.Split(id, tmux.FieldSep)
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts[:2] {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	w := parts[2]
	return len(w) > 1 && w[0] == '@' && strings.Trim(w[1:], "0123456789") == ""
}
