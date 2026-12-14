package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdr/ready"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/workerwatch"
)

// herdr-core (hc) workers.
//
// hc is its own backend: `--surface hc` names it. The worker verbs take
// `--surface`, defaulting to hc, the only worker surface since herdr moved to
// a plugin (#1523); `--surface herdr` is a usage error. There is one worker
// ledger per repo and hc session, so a worker launched on hc is found without
// the flag (CAM-812). See openspec/changes/archive/2026-10-31-add-hc-surface/design.md.

// Worker surfaces, as the --surface flag spells them.
const (
	workerSurfaceHerdr = "herdr"
	workerSurfaceHc    = "hc"
)

// errUnknownWorkerSurface refuses a --surface the worker verbs do not drive.
var errUnknownWorkerSurface = errors.New("--surface must be hc (only hc and rex are native surfaces; legacy herdr, cmux, and tmux adapters moved to plugins)")

// addWorkerSurfaceFlag adds the worker verbs' --surface flag.
func addWorkerSurfaceFlag(cmd *cobra.Command, target *string) {
	cmd.Flags().StringVar(target, "surface", workerSurfaceHc,
		"terminal manager the worker was launched in: hc (herdr-core)")
}

// checkWorkerSurface refuses a --surface value outside hc.
func checkWorkerSurface(name string) error {
	switch name {
	case workerSurfaceHc:
		return nil
	case workerSurfaceHerdr, "cmux", "tmux":
		return WithExitCode(fmt.Errorf("--surface %s: %w", name, errLegacyBackend), exitUsage)
	default:
		return WithExitCode(errUnknownWorkerSurface, exitUsage)
	}
}

// errHcNotOnPath reports that hc is not on PATH.
var errHcNotOnPath = errors.New("hc (herdr-core) not found on PATH")

// newHcAdapter resolves hc on PATH and builds the adapter, for the reason the
// other backends resolve theirs here: the sensitive runner needs an absolute
// path chosen before any command runs.
func newHcAdapter() (backend.Adapter, error) {
	a, err := newHcClient()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBackendUnavailable, err)
	}
	return a, nil
}

// newHcClient is the one place forgectl builds its hc runner: the worker
// verbs and `surface watch` both reach hc through the adapter it returns.
// A missing hc wraps errHcNotOnPath.
func newHcClient() (*hcadapter.Adapter, error) {
	path, err := osexec.LookPath("hc")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errHcNotOnPath, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve hc path: %w", termsafe.Error(err))
	}
	return hcadapter.New(exec.NewOSSensitiveRunner(), abs, os.Getenv)
}

// hcWatchSource is the watch's view of the shared hc adapter. It forwards
// the read-only calls only, so the watch cannot reach the adapter's send,
// keys or close. Its event stream runs through exec.OSRunner's scrubbed
// streaming call, which drops the same launcher handles the adapter's calls
// drop.
type hcWatchSource struct {
	a      *hcadapter.Adapter
	stream hcadapter.EventStreamer
}

func (s hcWatchSource) GetJSON(ctx context.Context, target string) ([]byte, error) {
	return s.a.GetJSON(ctx, target)
}

func (s hcWatchSource) ListJSON(ctx context.Context) ([]byte, error) { return s.a.ListJSON(ctx) }

func (s hcWatchSource) ReadText(ctx context.Context, target string) ([]byte, bool, error) {
	return s.a.ReadText(ctx, target)
}

func (s hcWatchSource) Events(ctx context.Context, w io.Writer) error {
	return s.a.StreamEvents(ctx, s.stream, w)
}

// lazyWatchSource is the watch's hc source when hc was not on PATH at
// start. Each call looks hc up again until it is found, then keeps that
// source, so installing hc while the view is open takes effect on the next
// refresh. Until then every call reports workerwatch.ErrNoHC. The event
// stream ended at start, so the view polls.
type lazyWatchSource struct {
	mu   sync.Mutex
	src  workerwatch.Source
	find func() (workerwatch.Source, error)
}

func (l *lazyWatchSource) source() (workerwatch.Source, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.src != nil {
		return l.src, nil
	}
	src, err := l.find()
	if err != nil {
		return nil, err
	}
	l.src = src
	return src, nil
}

func (l *lazyWatchSource) GetJSON(ctx context.Context, target string) ([]byte, error) {
	src, err := l.source()
	if err != nil {
		return nil, err
	}
	return src.GetJSON(ctx, target)
}

func (l *lazyWatchSource) ListJSON(ctx context.Context) ([]byte, error) {
	src, err := l.source()
	if err != nil {
		return nil, err
	}
	return src.ListJSON(ctx)
}

func (l *lazyWatchSource) ReadText(ctx context.Context, target string) ([]byte, bool, error) {
	src, err := l.source()
	if err != nil {
		return nil, false, err
	}
	return src.ReadText(ctx, target)
}

func (l *lazyWatchSource) Events(ctx context.Context, w io.Writer) error {
	src, err := l.source()
	if err != nil {
		return err
	}
	return src.Events(ctx, w)
}

// checkHcName refuses a display name hc would refuse, before anything is
// created. The adapter cannot check it: the name is sealed by then.
func checkHcName(name string) error {
	if err := hcadapter.CheckName(name); err != nil {
		return WithExitCode(fmt.Errorf("--name %q: %w", name, err), exitUsage)
	}
	return nil
}

// workerFinished reports a worker whose program exited cleanly, and its exit
// code. It is also workerIsGone: callers that only need "gone" ignore it.
func workerFinished(err error) (int, bool) {
	var fe *hcadapter.FinishedError
	if errors.As(err, &fe) {
		return fe.ExitCode, true
	}
	return 0, false
}

// workerIsGone reports a worker whose terminal is provably gone.
func workerIsGone(err error) bool {
	return errors.Is(err, hcadapter.ErrWorkerGone)
}

// goneReason names what is gone.
func goneReason(_ error) string {
	return "the worker's hc terminal is gone"
}

// surfaceNoun names what a reference points at, for messages: an hc
// terminal, or another backend's workspace.
func surfaceNoun(ref backend.Ref) string {
	if ref.Kind() == backend.KindHc {
		return "terminal"
	}
	return "workspace"
}

// hcScreenReader reads an hc worker as a ready.Screen. Status and agent come
// from hc's OSC 7501 report, text from `hc read`. With live set, a worker
// whose program has exited reads as gone, which ends ready, wait and brief at
// once; read itself still shows a finished worker's last screen.
func hcScreenReader(hc *hcadapter.Adapter, ref backend.Ref, live bool) func(context.Context) (ready.Screen, error) {
	return func(ctx context.Context) (ready.Screen, error) {
		w, err := hc.WorkerScreen(ctx, ref)
		if err != nil {
			return ready.Screen{}, err
		}
		return screenOfWorker(w, live)
	}
}

// screenOfWorker is hcScreenReader's decision, apart from its hc read. With
// live set, a worker whose program has exited is an error: a
// hcadapter.FinishedError (also gone) after a clean exit, plain gone after any
// other ending.
func screenOfWorker(w hcadapter.Worker, live bool) (ready.Screen, error) {
	if live && !w.Live {
		if w.Finished {
			return ready.Screen{}, &hcadapter.FinishedError{ExitCode: w.ExitCode}
		}
		return ready.Screen{}, fmt.Errorf("%w: its program has exited", hcadapter.ErrWorkerGone)
	}
	return ready.Screen{Text: w.Text, Agent: w.App, Status: w.Status}, nil
}

// hcBlocking is the Blocking name an hc worker's blocked status reports.
const hcBlocking = "hc blocked status"

// evaluateHcStatus is the readiness verdict for an hc worker, from its status
// alone. hc's manual says not to guess status from screen text, so the herdr
// prompt predicates are not consulted. The input box's contents are unknown,
// so Input is always empty.
func evaluateHcStatus(s ready.Screen) ready.Verdict {
	switch s.Status {
	case hcadapter.StatusIdle, hcadapter.StatusDone:
		return ready.Verdict{State: ready.StateReady}
	case hcadapter.StatusBlocked:
		return ready.Verdict{State: ready.StateBlocked, Blocking: hcBlocking,
			Reason: "hc reports the worker blocked: it needs a person (a permission prompt or a question) in its terminal"}
	case "":
		return ready.Verdict{State: ready.StateNotReady, Reason: "the worker has reported no status to hc yet"}
	}
	return ready.Verdict{State: ready.StateNotReady, Reason: fmt.Sprintf("hc reports status %q, want idle or done", s.Status)}
}

// evaluateHcWorker is ready and wait's verdict for an hc worker: hc's status
// first, then the screen, which must show the harness's input prompt and no
// dialog, the same two checks brief runs before it sends. Both come from the
// worker's own terminal output, so they catch an honest dialog; anything that
// can write to that terminal can forge both, and a verdict here is never a
// guarantee that no dialog is open (sendBriefHC's Escape covers that).
func evaluateHcWorker(table *ready.Table, harness string, s ready.Screen) ready.Verdict {
	if v := evaluateHcStatus(s); !v.Ready() {
		return v
	}
	return table.EvaluateText(harness, s.Text)
}

// vimModeLines are the mode indicators a vim-mode input box draws.
var vimModeLines = []string{"-- INSERT --", "-- NORMAL --", "-- VISUAL --"}

// vimModeTailRows is how many non-empty rows at the bottom of the screen
// vimModeShown reads: the mode line sits just under the input box, inside the
// footer, so older output and scrollback above it are never matched.
const vimModeTailRows = 6

// vimModeShown reports whether a row in the screen's prompt area is a vim
// mode indicator, the whole row and nothing else once trimmed. Output that
// merely contains one (a vim help page, a diff, this file) does not match.
func vimModeShown(text string) bool {
	rows := strings.Split(text, "\n")
	seen := 0
	for i := len(rows) - 1; i >= 0 && seen < vimModeTailRows; i-- {
		row := strings.TrimSpace(rows[i])
		if row == "" {
			continue
		}
		seen++
		if slices.Contains(vimModeLines, row) {
			return true
		}
	}
	return false
}

// hcBriefSteps is sendBriefHC's I/O, injected so each outcome is testable
// without hc.
type hcBriefSteps struct {
	// compose builds the line sent for a brief (worker.BriefLine): always in
	// forgectl's envelope; hc may add its own tag around it.
	compose func(text, marker string) string
	status  func(context.Context) (hcadapter.Worker, error)
	// screen reads the worker's screen text, and promptShown judges it with
	// the harness's prompt and dialog predicates (ready.Table.EvaluateText).
	screen      func(context.Context) (string, error)
	promptShown func(text string) ready.Verdict
	// escape sends one Escape to the worker, right before send, and refuses
	// when the worker's status or turn is no longer the checked one.
	escape func(ctx context.Context, checked hcadapter.Worker) error
	// send sends text, and refuses when the worker's status or turn is no
	// longer the checked one (hcadapter.SendBrief).
	send   func(ctx context.Context, text string, checked hcadapter.Worker) (hcadapter.SendResult, error)
	record func(worker.Brief) (int, error)
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
	// start bounds the wait for the turn to begin after the send.
	start    time.Duration
	interval time.Duration
	// lastTyped is when the worker's last typed brief was recorded, or the
	// zero time; its Escape went out just before then.
	lastTyped time.Time
	// name is the worker's name, for the refusals that name it.
	name string
	// clear bounds the wait, after the Escape, for the worker's screen to
	// show its input prompt empty. At least one read is made, one interval
	// after the Escape.
	clear time.Duration
}

// briefClearWait is how long a brief waits after its Escape for the worker's
// input box to read empty (forgectl#1447). The Escape's redraw lands well
// inside it; a person's draft does not clear itself, so a longer wait would
// only delay the refusal.
const briefClearWait = 2 * time.Second

// briefEscapeSpacing is the least time between the Escapes of two hc briefs
// to one worker. A second Escape inside a harness's double-press window opens
// a menu instead of closing a dialog (rewind in Claude Code; pi's window is
// 500 ms), and the paste and Enter that follow would land in it. One second is
// a margin over pi's documented window; Claude Code's is not documented.
const briefEscapeSpacing = time.Second

// escapeWait is how long a brief waits so its Escape comes at least
// briefEscapeSpacing after the previous one, recorded at last. A last time in
// the future (a clock step) waits the whole spacing, never longer.
func escapeWait(now, last time.Time) time.Duration {
	if last.IsZero() {
		return 0
	}
	wait := briefEscapeSpacing - now.Sub(last)
	switch {
	case wait <= 0:
		return 0
	case wait > briefEscapeSpacing:
		return briefEscapeSpacing
	}
	return wait
}

// awaitEmptyInput reads the worker's screen after the brief's Escape until it
// shows the harness's input prompt with an empty input box, and reports
// false with a refusal otherwise: a dialog or a gone terminal at once,
// anything else once s.clear has passed. The refusal names the worker and
// never quotes the box's text, which is untrusted and may be a person's
// draft.
func awaitEmptyInput(ctx context.Context, s hcBriefSteps) (briefResult, bool) {
	who := "the worker"
	if s.name != "" {
		who = "worker " + termsafe.SafeLineMax(s.name, maxLedgerFailureLen)
	}
	refuse := func(reason string, v ready.Verdict) (briefResult, bool) {
		return briefResult{Outcome: briefRefused, Step: "input", Blocking: v.Blocking,
			Reason: reason + "; the Escape was sent, and the brief was not typed or recorded"}, false
	}
	start := s.now()
	for {
		// Wait before every read, the first included: a read right after
		// the key can still return the screen from before the Escape, which
		// already passed the checks.
		if err := s.sleep(ctx, s.interval); err != nil {
			return refuse("canceled while waiting for "+who+"'s input box to read empty: "+err.Error(), ready.Verdict{})
		}
		var last string
		shown, err := s.screen(ctx)
		switch {
		case errors.Is(err, hcadapter.ErrWorkerGone):
			// A closed worker will not come back within s.clear.
			return refuse(who+"'s terminal is gone; it closed while brief waited for its input box to read empty", ready.Verdict{})
		case err != nil:
			last = "its screen could not be read: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
		default:
			switch v := s.promptShown(shown); {
			case v.State == ready.StateBlocked:
				return refuse(who+"'s screen shows a dialog after the Escape: "+v.Reason, v)
			case !v.Ready():
				last = "its screen does not show the input prompt: " + v.Reason
			case v.Input != "":
				last = "it holds text, such as a draft someone is typing; clear it in the worker's terminal and brief again"
			default:
				return briefResult{}, true
			}
		}
		if s.now().Sub(start)+s.interval > s.clear {
			return refuse(fmt.Sprintf("%s's input box did not read empty within %s after the Escape: %s", who, s.clear, last), ready.Verdict{})
		}
	}
}

// sendBriefHC sends a typed brief to an hc worker.
//
// hc's send pastes and submits in one call, so there is no read-back step,
// and hc cannot type without submitting. Two checks run first: the status
// must be idle or done, and the screen must show the harness's input prompt,
// empty, with no dialog. Both come from the worker's own terminal output,
// so anything that can write to that terminal can forge both: three printed
// lines make an empty prompt appear under a real dialog. The checks stop an
// honest worker's dialog; they do not stop a forger.
//
// What keeps Enter off a dialog is the key sent right before the paste: one
// Escape (escape). Claude Code's Esc closes an open dialog and declines a
// permission prompt, Codex maps Esc to cancel on its approval prompts, and
// pi's Escape cancels a selection, so the first key any dialog open at that
// moment sees is a refusal. A worker's prompt is never in vim mode, where
// Esc would switch to NORMAL (worker settings pin editorMode "normal"), and a
// screen that shows a vim mode line is refused as a backstop. Escape also
// interrupts a running turn and hc keys has no idle guard, so the Escape
// re-reads the worker and refuses unless its status and turn are the checked
// ones. The limits: a dialog drawn after the post-Escape read (below) and
// before hc pastes is not covered, nor a turn that starts in the one round
// trip between that re-read and the key. hc also refuses a blocked terminal
// itself, and --force is never passed.
//
// After the Escape the screen is read again, until it shows the input prompt
// empty or s.clear passes (forgectl#1447): text typed into the input box
// since the first check, a person's draft, would otherwise have the paste
// land on it or merged into it, and hc can hold a paste for seconds while a
// draft sits there. A box that does not read empty refuses, naming the
// worker, with nothing typed or recorded. The window left is the ledger write
// and the one hc round trip between that read and the paste.
//
// The marker is recorded after the Escape and the empty-input read and before
// the send, so a turn that started always has its marker in the ledger and a
// refused Escape leaves none.
func sendBriefHC(ctx context.Context, s hcBriefSteps, text, marker string) briefResult {
	refuse := func(step, reason string, v ready.Verdict) briefResult {
		return briefResult{Outcome: briefRefused, Step: step, Blocking: v.Blocking, Reason: reason}
	}
	// A retry right after a brief would send its Escape inside the harness's
	// double-press window. The wait comes before the checks, so they still
	// read the worker right before the Escape.
	if wait := escapeWait(s.now(), s.lastTyped); wait > 0 {
		if err := s.sleep(ctx, wait); err != nil {
			return refuse("check", "canceled while spacing this brief's Escape from the last one: "+err.Error(), ready.Verdict{})
		}
	}
	before, err := s.status(ctx)
	if err != nil {
		return refuse("check", "the worker's terminal could not be read: "+termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen), ready.Verdict{})
	}
	if !before.Live {
		return refuse("check", "the worker's program has exited", ready.Verdict{})
	}
	if v := evaluateHcStatus(ready.Screen{Status: before.Status}); !v.Ready() {
		return refuse("check", "the worker is not waiting for input: "+v.Reason, v)
	}
	shown, err := s.screen(ctx)
	if err != nil {
		return refuse("check", "the worker's screen could not be read: "+termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen), ready.Verdict{})
	}
	switch v := s.promptShown(shown); {
	case v.State == ready.StateBlocked:
		return refuse("check", "hc reports the worker "+before.Status+", but its screen shows a dialog: "+v.Reason, v)
	case !v.Ready():
		return refuse("check", "hc reports the worker "+before.Status+", but its screen does not show the input prompt: "+v.Reason, v)
	case v.Input != "":
		return refuse("check", "the worker's input box already holds text; clear it in the worker's terminal first", v)
	case vimModeShown(shown):
		return refuse("check", "the worker's input box shows a vim mode line, where the Escape sent before the paste would switch modes instead of closing a dialog; switch the worker's prompt out of vim mode in its terminal and brief again", v)
	}

	if err := s.escape(ctx, before); err != nil {
		// An Escape whose delivery is unknown may have reached the worker,
		// and nothing recorded it. Holding the spacing here keeps a retry
		// that follows at once from sending the second press.
		if errors.Is(err, hcadapter.ErrSendFailed) {
			_ = s.sleep(ctx, briefEscapeSpacing) // a canceled hold still refuses below
		}
		return refuse("escape", "the Escape that closes any open dialog before the paste was refused or failed, and may or may not have reached the worker; the brief was not typed or recorded: "+
			termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen), ready.Verdict{})
	}
	if res, ok := awaitEmptyInput(ctx, s); !ok {
		// The Escape went out and nothing records it: hold the spacing so a
		// retry at once does not double-press.
		_ = s.sleep(ctx, briefEscapeSpacing) // a canceled hold still refuses
		return res
	}
	count, err := s.record(worker.Brief{Marker: marker, SentAt: s.now().UTC(), Via: worker.ViaTyped})
	if err != nil {
		// The Escape went out and no record says when, so the next brief
		// could not space from it: hold the spacing here instead.
		_ = s.sleep(ctx, briefEscapeSpacing) // a canceled hold still refuses below
		return refuse("record", "the brief could not be recorded in the worker ledger, so its text was not sent (the Escape before it was): "+
			termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen), ready.Verdict{})
	}
	sent, err := s.send(ctx, s.compose(text, marker), before)
	switch {
	case errors.Is(err, hcadapter.ErrSendRefused):
		return refuse("send", "hc refused the send and typed nothing; the brief is recorded in the ledger: "+
			termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen), ready.Verdict{})
	case err != nil:
		return briefResult{Outcome: briefUnconfirmed, Step: "send", Marker: marker, Count: count,
			Reason: "the send failed, and whether it reached the worker is unknown: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)}
	}
	if sent.Status == hcadapter.StatusWorking || sent.Turn > before.Turn {
		return briefResult{Outcome: briefSent, Marker: marker, Count: count}
	}

	start := s.now()
	var last string
	for {
		w, err := s.status(ctx)
		switch {
		case err != nil:
			last = "read failed: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
		case w.Status == hcadapter.StatusWorking || w.Turn > before.Turn:
			return briefResult{Outcome: briefSent, Marker: marker, Count: count}
		case w.Status == hcadapter.StatusBlocked:
			return briefResult{Outcome: briefUnconfirmed, Step: "start", Marker: marker, Count: count, Blocking: hcBlocking,
				Reason: "the brief was sent, then hc reported the worker blocked instead of starting a turn"}
		default:
			last = fmt.Sprintf("hc reports status %q", w.Status)
		}
		if s.now().Sub(start)+s.interval > s.start {
			return briefResult{Outcome: briefUnconfirmed, Step: "start", Marker: marker, Count: count,
				Reason: fmt.Sprintf("the brief was sent, but no working turn was seen within %s: %s", s.start, last)}
		}
		if err := s.sleep(ctx, s.interval); err != nil {
			return briefResult{Outcome: briefUnconfirmed, Step: "start", Marker: marker, Count: count,
				Reason: "canceled after the send: " + err.Error()}
		}
	}
}
