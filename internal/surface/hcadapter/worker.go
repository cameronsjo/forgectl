package hcadapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// screenLines is how many history rows above the screen `hc read` returns,
// so a REPORT line that scrolled off the visible screen is still found.
const screenLines = "200"

var (
	// ErrWorkerGone reports a worker whose terminal no longer exists on the
	// core its reference was bound to.
	ErrWorkerGone = errors.New("hc: the worker's terminal is gone")
	// ErrWorkerFinished reports a worker whose program exited cleanly (exit 0
	// or 130, no signal). errors.Is(err, ErrWorkerGone) is also true, so every
	// caller that treats a finished worker as gone keeps doing so.
	ErrWorkerFinished = errors.New("hc: the worker has finished")
	// ErrUnreadable reports a read that cannot say what the worker shows. It
	// is never a verdict about the worker.
	ErrUnreadable = errors.New("hc: the worker's terminal could not be read")
	// ErrSendRefused reports a send hc refused before typing anything: the
	// worker is blocked, finished, or not in the expected status.
	ErrSendRefused = errors.New("hc: the send was refused and nothing was typed")
	// ErrSendFailed reports a send whose outcome is unknown: the text may
	// have arrived.
	ErrSendFailed = errors.New("hc: the send failed, and whether it reached the worker is unknown")
)

// FinishedError is the error for a worker whose program exited cleanly. It
// matches both ErrWorkerFinished and ErrWorkerGone under errors.Is.
type FinishedError struct {
	ExitCode int
}

func (e *FinishedError) Error() string {
	return fmt.Sprintf("%s (exit %d)", ErrWorkerFinished.Error(), e.ExitCode)
}

// Is makes a finished worker also read as a gone one, so every caller that
// treats a finished program as gone keeps doing so.
func (e *FinishedError) Is(target error) bool {
	return target == ErrWorkerFinished || target == ErrWorkerGone
}

// Worker is one read of a worker's terminal.
type Worker struct {
	// Live is false once the worker's program has exited.
	Live bool
	// Finished is true when the program exited cleanly (exit 0 or 130, no
	// signal); ExitCode is then its exit status.
	Finished bool
	ExitCode int
	// Status is hc's OSC 7501 state: idle, working, done, blocked, error,
	// or "" when the program has reported none yet.
	Status string
	// App is the program that reported the status, such as "claude-code".
	App string
	// Turn is hc's turn counter for the terminal.
	Turn int
	// Complete is hc's word that Text holds the whole screen and history. A
	// live worker's WorkerScreen is always complete (it refuses one that is
	// not), and its WorkerPromptScreen is not when only the screen could be
	// read; a finished worker's is answered from history and may be cut off.
	Complete bool
	// Text is the screen plus up to screenLines rows of history. It is
	// untrusted: matched against, never rendered raw.
	Text string
}

// WorkerStatus reads the worker's status without its screen.
func (a *Adapter) WorkerStatus(ctx context.Context, ref backend.Ref) (Worker, error) {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return Worker{}, err
	}
	return workerOf(t), nil
}

// workerOf is the Worker for one read of a terminal, without a screen.
func workerOf(t terminal) Worker {
	w := Worker{Live: t.State == stateLive, Status: t.Status.State, App: t.Status.App, Turn: t.Turn}
	w.ExitCode, w.Finished = t.CleanExit()
	return w
}

// WorkerScreen reads the worker's status, its screen and its history. A live
// worker's read that hc could not return whole is ErrUnreadable: it could hide
// a REPORT line and read as "no report yet".
func (a *Adapter) WorkerScreen(ctx context.Context, ref backend.Ref) (Worker, error) {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return Worker{}, err
	}
	w, err := a.readTerminal(ctx, t, exec.MustFixed("--lines"), exec.MustFixed(screenLines))
	if err != nil {
		return Worker{}, err
	}
	if w.Live && !w.Complete {
		return Worker{}, errIncomplete
	}
	return w, nil
}

// WorkerPromptScreen is WorkerScreen for a caller that judges only the prompt
// at the bottom of the screen (ready and brief). When hc could not return a
// live worker's history whole, or the history passed forgectl's own output
// limit (exec.MaxOutputBytes), it reads the screen alone, and refuses only
// when hc could not return that whole either (forgectl#1471). Text then holds
// no history and Complete is false, so it proves nothing about a missing
// REPORT line.
func (a *Adapter) WorkerPromptScreen(ctx context.Context, ref backend.Ref) (Worker, error) {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return Worker{}, err
	}
	w, err := a.readTerminal(ctx, t, exec.MustFixed("--lines"), exec.MustFixed(screenLines))
	tooLong := t.State == stateLive && errors.Is(err, exec.ErrOutputLimit)
	if !tooLong && (err != nil || !w.Live || w.Complete) {
		return w, err
	}
	// Without --lines hc read returns the screen alone, so its "complete" is
	// about the screen.
	if w, err = a.readTerminal(ctx, t); err != nil {
		return Worker{}, err
	}
	if !w.Complete {
		return Worker{}, errIncomplete
	}
	w.Complete = false
	return w, nil
}

// errIncomplete is a live terminal's read that hc could not return whole.
var errIncomplete = fmt.Errorf("%w: hc read returned an incomplete screen", ErrUnreadable)

// readTerminal runs one `hc read --json` with the extra options on a terminal
// owned already proved to be the worker's. hc says in Complete when it could
// not return everything asked for, and each caller decides what that means. A
// finished terminal never reads complete (hc answers from history), and its
// text is no verdict: ready, wait and brief's screen reads check Live first,
// and surface read --report checks Complete before it calls a missing REPORT
// line absent.
func (a *Adapter) readTerminal(ctx context.Context, t terminal, options ...exec.Arg) (Worker, error) {
	args := append([]exec.Arg{exec.MustFixed("read"), exec.MustFixed("--json")}, options...)
	args = append(args, exec.EndOfOptions(), exec.Opaque(t.Address))
	res, runErr := a.run.RunSensitive(ctx, a.command(exec.KindHcRead, args...))
	if runErr != nil {
		return Worker{}, fmt.Errorf("%w: hc read: %w", ErrUnreadable, classifyRunError(runErr))
	}
	var read struct {
		Complete bool   `json:"complete"`
		Text     string `json:"text"`
	}
	if derr := decodeStdout(res.Stdout, &read); derr != nil {
		return Worker{}, fmt.Errorf("%w: %v", ErrUnreadable, derr)
	}
	w := workerOf(t)
	w.Text = strings.TrimRight(read.Text, "\n")
	w.Complete = read.Complete
	return w, nil
}

// SendResult is what hc reported for an accepted send.
type SendResult struct {
	// Status is the worker's status hc reported with the send, or "".
	Status string
	// Turn is hc's turn counter after the send.
	Turn int
}

// SendBrief pastes text into the worker and submits it, with `hc send`.
//
// It never passes --force: hc refuses a blocked terminal, and that refusal is
// the operator's decision to make, not forgectl's. checked is the status and
// turn the caller read before its own checks and the Escape. SendBrief
// re-reads the terminal and refuses, typing nothing, unless it is still
// forgectl's, live, at the checked turn, and idle or done: a turn that started
// since the check, or a dialog hc now reports as blocked, gets no text.
//
// When either the checked or the re-read status is idle, hc also types only
// while it is still idle (`--if idle`), which closes the window to the one hc
// call. hc's --if takes no "done", so a worker checked and still done is sent
// to without it, and the re-read is the
// whole check: the window left is one hc round trip, the same as PressEscape's.
// The re-read accepts idle where done was checked (and the reverse): the Escape
// before the send may make a harness report again, and neither status means a
// turn is running.
//
// Every failure before hc is asked, the identity checks included, wraps
// ErrSendRefused: nothing was typed.
func (a *Adapter) SendBrief(ctx context.Context, ref backend.Ref, text string, checked Worker) (SendResult, error) {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return SendResult{}, fmt.Errorf("%w: %w", ErrSendRefused, err)
	}
	if t.State != stateLive {
		return SendResult{}, fmt.Errorf("%w: the worker's program has exited", ErrSendRefused)
	}
	if !atPrompt(t.Status.State) || t.Turn != checked.Turn {
		return SendResult{}, fmt.Errorf("%w: the worker changed since it was checked (status %q turn %d, now %q turn %d)",
			ErrSendRefused, checked.Status, checked.Turn, t.Status.State, t.Turn)
	}
	args := []exec.Arg{exec.MustFixed("send"), exec.MustFixed("--json")}
	// --if idle goes with the send when either read saw idle: a worker
	// checked idle and re-read done keeps hc's own guard, which then refuses
	// rather than typing into a worker whose status moved.
	if t.Status.State == StatusIdle || checked.Status == StatusIdle {
		args = append(args, exec.MustFixed("--if"), exec.MustFixed("idle"))
	}
	args = append(args, exec.EndOfOptions(), exec.Opaque(t.Address), exec.Opaque(text))
	res, runErr := a.run.RunSensitive(ctx, a.textCommand(args...))
	if runErr != nil {
		switch kind := errorKind(res.Stderr); kind {
		case kindBlocked, kindStatusMismatch, kindFinished:
			return SendResult{}, fmt.Errorf("%w: hc reports %s", ErrSendRefused, refusalKind(kind))
		}
		return SendResult{}, fmt.Errorf("%w: %v", ErrSendFailed, classifyRunError(runErr))
	}
	var sent struct {
		Status status `json:"status"`
		Turn   int    `json:"turn"`
	}
	if derr := decodeStdout(res.Stdout, &sent); derr != nil {
		// hc accepted the send; only its reply is unreadable.
		return SendResult{}, nil
	}
	return SendResult{Status: sent.Status.State, Turn: sent.Turn}, nil
}

// atPrompt reports a status at which a worker waits for input: idle or done.
func atPrompt(status string) bool { return status == StatusIdle || status == StatusDone }

// PressEscape sends one Escape to the worker with `hc keys`, so the first key
// any open dialog sees is a refusal: Claude Code's Esc closes a dialog and
// declines a permission prompt, Codex maps Esc to cancel on its approval
// prompts, and pi's Escape cancels a selection. These are each harness's
// default bindings; an operator who rebinds Escape voids this. At an idle
// prompt one Escape does nothing a brief cares about; only a second Escape
// within the harness's double-press window opens a menu.
//
// Escape also interrupts a running turn, and hc keys has no idle guard like
// send's --if idle. So it first re-reads the terminal and refuses unless it
// is still forgectl's, live, and at the status and turn the caller checked
// (want): a turn that started since then is left alone. The window left is
// the one hc round trip between that read and the key.
func (a *Adapter) PressEscape(ctx context.Context, ref backend.Ref, want Worker) error {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSendRefused, err)
	}
	if t.State != stateLive {
		return fmt.Errorf("%w: the worker's program has exited", ErrSendRefused)
	}
	if t.Status.State != want.Status || t.Turn != want.Turn {
		return fmt.Errorf("%w: the worker changed since it was checked (status %q turn %d, now %q turn %d)",
			ErrSendRefused, want.Status, want.Turn, t.Status.State, t.Turn)
	}
	if _, runErr := a.run.RunSensitive(ctx, a.command(exec.KindHcKeys,
		exec.MustFixed("keys"),
		exec.MustFixed("--json"),
		exec.EndOfOptions(),
		exec.Opaque(t.Address),
		exec.MustFixed("esc"),
	)); runErr != nil {
		return fmt.Errorf("%w: hc keys: %v", ErrSendFailed, classifyRunError(runErr))
	}
	return nil
}

func refusalKind(kind string) string {
	switch kind {
	case kindBlocked:
		return "the worker is blocked"
	case kindFinished:
		return "the worker has finished"
	default:
		return "a status mismatch"
	}
}

// TerminalID returns the worker's hc address, the handle `hc send` and
// `hc read` take.
func (a *Adapter) TerminalID(ctx context.Context, ref backend.Ref) (string, error) {
	t, err := a.owned(ctx, ref)
	if err != nil {
		return "", err
	}
	return t.Address, nil
}

// owned locates the reference's terminal and maps the outcome onto the
// worker errors.
func (a *Adapter) owned(ctx context.Context, ref backend.Ref) (terminal, error) {
	t, state, cause := a.locate(ctx, ref)
	switch state {
	case locateFound:
		return t, nil
	case locateAbsent:
		return terminal{}, ErrWorkerGone
	case locateMismatch, locateUnreadable, locateInvalid:
	}
	if down := CoreDown(cause); down != nil {
		return terminal{}, fmt.Errorf("%w: %w", ErrUnreadable, down)
	}
	return terminal{}, fmt.Errorf("%w: %v", ErrUnreadable, cause)
}

// SendLine types text into the hc terminal at addr and submits it, with `hc
// send`. The desk uses it to tell an asking agent that its ask was answered.
//
// hc presses Enter after the text, so SendLine first reads the terminal and
// types nothing unless it is live, runs an agent harness hc recognizes (a
// status app such as claude-code, so never a bare shell, an editor or a
// REPL), and sits at its prompt (idle or done). With idle it also passes
// `--if idle`, so hc refuses if a turn starts between the read and the send.
// It never passes --force, so hc's own refusal of a blocked terminal stands.
func (a *Adapter) SendLine(ctx context.Context, addr, text string) error {
	if addr == "" || strings.ContainsAny(addr, " \t\r\n") || strings.HasPrefix(addr, "-") {
		return fmt.Errorf("%w: %q is not a terminal address", ErrSendRefused, addr)
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: the text must be one line with no control or format characters", ErrSendRefused)
		}
	}
	t, state, cause := a.get(ctx, addr)
	switch {
	case state == getAbsent:
		return fmt.Errorf("%w: no terminal at %s", ErrSendRefused, addr)
	case state != getFound:
		return fmt.Errorf("%w: read %s: %v", ErrSendRefused, addr, cause)
	case t.State != stateLive:
		return fmt.Errorf("%w: the program at %s has exited", ErrSendRefused, addr)
	case t.Status.App == "":
		return fmt.Errorf("%w: %s is not running an agent hc recognizes", ErrSendRefused, addr)
	case t.Status.App == forgectlStatusApp:
		// forgectl's own root report (internal/progstatus) sets app=forgectl on
		// the terminal it runs in; that is a forgectl command, not an agent at
		// its prompt, and a stale done there must not read as one.
		return fmt.Errorf("%w: %s carries a status forgectl itself reported, not an agent's", ErrSendRefused, addr)
	case !atPrompt(t.Status.State):
		return fmt.Errorf("%w: %s is %s, not at its prompt", ErrSendRefused, addr, statusWord(t.Status.State))
	}
	args := []exec.Arg{exec.MustFixed("send"), exec.MustFixed("--json")}
	if t.Status.State == StatusIdle {
		args = append(args, exec.MustFixed("--if"), exec.MustFixed("idle"))
	}
	args = append(args, exec.EndOfOptions(), exec.Opaque(addr), exec.Opaque(text))
	// No forgectl envelope here, unlike a brief: the desk line must do
	// nothing at a shell prompt, and a <…> tag is a shell redirect there. hc
	// may still wrap it in its own tag, since this send keeps the sender keys.
	res, runErr := a.run.RunSensitive(ctx, a.textCommand(args...))
	if runErr != nil {
		switch kind := errorKind(res.Stderr); kind {
		case kindBlocked, kindStatusMismatch, kindFinished:
			return fmt.Errorf("%w: hc reports %s", ErrSendRefused, refusalKind(kind))
		}
		return fmt.Errorf("%w: %v", ErrSendFailed, classifyRunError(runErr))
	}
	return nil
}

// forgectlStatusApp is the app name forgectl's own status reports carry.
const forgectlStatusApp = meta.AppName

// statusWord names a status for an error, "unknown" when hc gave none.
func statusWord(s string) string {
	if s == "" {
		return "in an unknown state"
	}
	return s
}
