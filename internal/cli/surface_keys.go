package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/ready"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface keys <name> <key>` presses one key in the terminal of a worker
// that is stopped at a question, so a coordinator can page through the
// question and close it, then answer with `surface brief`. It sends no key
// that approves anything, and refuses every other dialog.

// keysTimeout bounds the whole call: the lock, three hc calls and the hold
// after an esc.
const keysTimeout = 30 * time.Second

// Keys outcomes. Additive changes only (ADR-0008 rule 2).
const (
	// keysPressed: hc took the key.
	keysPressed = "pressed"
	// keysRefused: no key was sent.
	keysRefused = "refused"
	// keysUnconfirmed: hc failed after it was asked, so the key may have
	// arrived.
	keysUnconfirmed = "unconfirmed"
)

// keysResult is what `surface keys --json` prints.
type keysResult struct {
	Name     string `json:"name"`
	Harness  string `json:"harness"`
	Key      string `json:"key"`
	Outcome  string `json:"outcome"`
	Blocking string `json:"blocking,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type keysOptions struct {
	Repo string
	// Surface is the worker surface: hc, the default and the only one accepted.
	Surface string
	Name    string
	Key     string
	JSON    bool
}

func newSurfaceKeysCmd(deps module.Deps) *cobra.Command {
	opts := keysOptions{}
	cmd := &cobra.Command{
		Use:   "keys <name> <key>",
		Short: "Press one key in a worker stopped at a question",
		Long: `keys presses one key in the terminal of a worker that is stopped at a question.

<key> is one of:

  esc        close the question; the worker goes back to its input prompt
  up, down   move the highlight
  tab        show the next question, when the dialog holds several; it does
             nothing on the free-text row or the last page

Nothing else is accepted, and one call sends one key. enter and space are left
out on purpose: they pick an option, and enter on a permission prompt picks
Yes. To answer a question, read it with surface read, close it with esc, wait
for surface ready, and send the answer with surface brief.

keys acts only on a worker in this repo's ledger whose terminal still carries
forgectl's ownership label. It sends a key only when hc reports the worker
blocked and the screen ends in Claude Code's question dialog with nothing
picked or typed on the page shown, and every option in view. It refuses a
permission prompt, a folder-trust, plan-approval or MCP server dialog, any menu,
an input prompt, and every Codex and pi screen. A person answers those in the
worker's terminal.

The limits: hc keys cannot be told to press only if the screen is unchanged, so
the key goes to whatever is drawn in the one hc call after the read. None of
the four keys approves a dialog drawn there: esc declines it, and up and down
move the highlight a person's next Enter picks. An esc in that moment also
closes an answer someone just started, or interrupts a turn that just resumed.
Text typed on another page of a dialog with several questions is not visible,
and an esc moves it to the input box. The check reads the worker's own terminal
output, which a process writing to that terminal can forge.

keys refuses inside a drain worker (FORGECTL_DRAIN_WORKER set).

Exit 0: hc took the key; read the screen to see what it did. Exit 1: refused
(no key was sent) or unconfirmed (hc failed, and the key may have arrived;
read the screen before you press again). --json's outcome tells them apart.
Exit 2: a usage or setup error, an unknown key included.

  forgectl surface read fix-login
  forgectl surface keys fix-login tab
  forgectl surface keys fix-login esc --json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name, opts.Key = args[0], args[1]
			return runSurfaceKeys(cmd, deps, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Repo, "repo", ".", "repository the worker was launched from (project name or path)")
	addWorkerSurfaceFlag(cmd, &opts.Surface)
	cmd.Flags().BoolVar(&opts.JSON, "json", false, `print {"name","harness","key","outcome","blocking","reason"} as JSON`)
	return cmd
}

func runSurfaceKeys(cmd *cobra.Command, deps module.Deps, opts keysOptions) error {
	// A worker must not press keys in a sibling worker's terminal.
	if err := refuseInDrainWorker(os.Getenv, "surface keys"); err != nil {
		return err
	}
	key, err := hcadapter.ParseKey(opts.Key)
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	w, err := openWorker(cmd.Context(), cmd.ErrOrStderr(), deps, opts.Repo, opts.Name, opts.Surface)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), keysTimeout)
	defer cancel()
	res := pressKeyLocked(ctx, w.led.LockBrief, w.row, key, keysSteps{
		press: func(ctx context.Context, allow func(hcadapter.Worker) error) error {
			return w.hc.PressKey(ctx, w.ref, key, allow)
		},
		evaluate: func(text string) ready.Verdict { return w.table.EvaluateText(w.row.Harness, text) },
		sleep:    resume.SleepContext,
	})
	res.Name, res.Harness, res.Key = w.row.Name, w.row.Harness, string(key)
	// The seam logs every hc call by kind alone; the key is one of four
	// fixed words, so this names it.
	slog.Info("Finished a key request for a worker's terminal.", "worker", res.Name, "key", res.Key, "outcome", res.Outcome, "blocking", res.Blocking)
	return reportKeys(cmd, res, opts.JSON)
}

// keysSteps is the key press's I/O, injected so each refusal is testable
// without hc.
type keysSteps struct {
	// press sends the key when its argument accepts the worker's screen
	// (hcadapter.PressKey).
	press func(ctx context.Context, allow func(hcadapter.Worker) error) error
	// evaluate names the dialog on a refused screen, for the message only.
	evaluate func(text string) ready.Verdict
	sleep    func(context.Context, time.Duration) error
}

// pressKeyLocked presses key under the worker's brief lock, so it never lands
// between a brief's screen check and its paste. An esc that may have arrived
// holds the lock for briefEscapeSpacing: a brief that followed at once would
// send its own Escape inside the harness's double-press window.
func pressKeyLocked(ctx context.Context, lock func(context.Context, string) (func(), worker.Row, error), opened worker.Row, key hcadapter.Key, s keysSteps) keysResult {
	release, row, err := lock(ctx, opened.Name)
	if err != nil {
		return keysResult{Outcome: keysRefused,
			Reason: "the worker's brief lock was not taken, so no key was sent: " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)}
	}
	defer release()
	if !worker.SameRow(opened)(row) {
		return keysResult{Outcome: keysRefused, Reason: "the worker's ledger row changed since it was read, so no key was sent"}
	}
	var blocking string
	err = s.press(ctx, func(w hcadapter.Worker) error {
		var refusal error
		blocking, refusal = questionOnly(row.Harness, w, s.evaluate)
		return refusal
	})
	if errors.Is(err, hcadapter.ErrSendRefused) {
		return keysResult{Outcome: keysRefused, Blocking: blocking, Reason: unreadableReason(err)}
	}
	if key == hcadapter.KeyEsc {
		// Not under ctx: a deadline or Ctrl-C is when the esc's fate is least
		// known, and the hold must still run.
		_ = s.sleep(context.WithoutCancel(ctx), briefEscapeSpacing)
	}
	if err != nil {
		return keysResult{Outcome: keysUnconfirmed, Reason: unreadableReason(err)}
	}
	return keysResult{Outcome: keysPressed}
}

// questionOnly refuses a worker unless hc reports it blocked and its screen
// ends in a question nobody has started to answer. blocking names the dialog
// it saw instead, when the readiness table knows it.
func questionOnly(harness string, w hcadapter.Worker, evaluate func(string) ready.Verdict) (blocking string, err error) {
	reason, ok := ready.UntouchedQuestion(harness, w.Text)
	if !ok {
		if v := evaluate(w.Text); v.State == ready.StateBlocked {
			return v.Blocking, fmt.Errorf("%s (showing the %s)", reason, v.Blocking)
		}
		return "", errors.New(reason)
	}
	if w.Status != hcadapter.StatusBlocked {
		return "", fmt.Errorf("the screen shows a question, but hc reports status %q, want blocked", w.Status)
	}
	return "", nil
}

// reportKeys prints the result and returns exit 1 for anything but pressed.
func reportKeys(cmd *cobra.Command, r keysResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		if err := writeJSON(out, r); err != nil {
			return err
		}
		if r.Outcome == keysPressed {
			return nil
		}
		return newSilentCodedError(exitFailed)
	}
	if r.Outcome == keysPressed {
		_, err := fmt.Fprintf(out, "%s: pressed %s\n", r.Name, r.Key)
		return err
	}
	return WithExitCode(fmt.Errorf("%s to %s %s: %s", r.Key, r.Name, r.Outcome, termsafe.SafeLineMax(r.Reason, 300)), exitFailed)
}
