// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/slot"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// slotModule declares `slot`: a machine-wide limit on how many heavy runs go
// at once. See docs/commands/slot.md.
var slotModule = module.Manifest{
	Name: "slot",
	Tier: module.TierExtension,
	New:  newSlotCmd,
}

// slotLine is the machine's line, a seam for tests.
var slotLine = slot.Default

// slotEnv names the slot a command runs in, so a `slot run` inside it does not
// wait for a second one: with every slot held by such an outer run, none of
// them could ever finish.
const slotEnv = "FORGECTL_SLOT"

const (
	slotDefaultWait = 30 * time.Minute
	// exitSlotTimeout is EX_TEMPFAIL, as `desk watch` uses it at its deadline.
	exitSlotTimeout = 75
	slotDirRunes    = 120
)

func slotUsage(format string, args ...any) error {
	return withJSONUsageCode(WithExitCode(fmt.Errorf(format, args...), classExit(classUsage)))
}

func newSlotCmd(module.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slot",
		Short: "Limit how many heavy runs go at once on this machine",
		Long: `slot lets every session on this machine share one limit on heavy runs, such
as test suites and builds. A script wraps the heavy step:

  forgectl slot run -- go test ./...    wait for a slot, then run the command
  forgectl slot ls                      who runs and who waits`,
		Args:          safeRootArgs,
		RunE:          showRootHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.SuggestionsMinimumDistance = 2
	cmd.AddCommand(newSlotRunCmd(), newSlotLsCmd())
	return cmd
}

func newSlotRunCmd() *cobra.Command {
	var limit int
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "run <command> [args...]",
		Short: "Wait for a slot, then run a command in it",
		Long: `Put --max and --wait before the command; everything from its name on is the
command's, with or without a -- in front:

  forgectl slot run --max 2 --wait 10m -- go test ./...

run waits until nobody is ahead in the line and fewer than --max commands
hold a slot, then runs the command. While it waits it prints one line to
stderr saying who runs and who is ahead, and one more when it starts. The
slot is free again when the command ends or this process dies.

It exits with the command's own code, or 128 plus the signal that killed it.
Its own failures exit 2 for a bad call or a command that is not found, 75 when
--wait ran out (the command did not run), and 1 for anything else.

A slot run inside a slot run uses the outer slot and does not wait.`,
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 {
				return slotUsage("slot run: --max must be at least 1")
			}
			if wait < 0 {
				return slotUsage("slot run: --wait must not be negative")
			}
			return runInSlot(cmd.Context(), cmd.ErrOrStderr(), limit, wait, args)
		},
	}
	// Everything from the command's name on is the command's, `--` or not.
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().IntVar(&limit, "max", slot.DefaultMax(), "start only when fewer than this many commands hold a slot; the default is this machine's performance cores")
	cmd.Flags().DurationVar(&wait, "wait", slotDefaultWait, "give up and exit 75 after this long in the line; 0 does not wait")
	return cmd
}

func runInSlot(ctx context.Context, stderr io.Writer, limit int, wait time.Duration, argv []string) error {
	// Looked up before joining the line, so a typo does not wait to fail.
	path, err := osexec.LookPath(argv[0])
	if err != nil {
		return slotUsage("slot run: cannot run the command: %w", err)
	}
	line, err := slotLine()
	if err != nil {
		return slotFailure(err)
	}
	env := os.Environ()
	if id := os.Getenv(slotEnv); id != "" {
		held, err := line.Holds(ctx, id)
		if err != nil {
			return slotFailure(err)
		}
		if held {
			return runSlotCommand(path, argv, env)
		}
	}

	dir, _ := os.Getwd() // only a description for the others in the line
	joined := time.Now()
	waited := false
	held, err := line.Acquire(ctx, slot.Request{
		Max:     limit,
		Wait:    wait,
		Program: filepath.Base(argv[0]),
		Dir:     dir,
		OnWait: func(st slot.Status) {
			waited = true
			fmt.Fprintln(stderr, slotWaitLine(st, limit, wait, time.Now())) //nolint:errcheck // a diagnostic
		},
	})
	if errors.Is(err, slot.ErrTimeout) {
		return WithExitCode(fmt.Errorf("slot run: %w (--wait %s); the command did not run. `forgectl slot ls` shows who holds the slots", err, slotAge(wait)), exitSlotTimeout)
	}
	if err != nil {
		return slotFailure(err)
	}
	defer held.Release()
	if waited {
		fmt.Fprintf(stderr, "forgectl slot: got a slot after %s\n", slotAge(time.Since(joined))) //nolint:errcheck // a diagnostic
	}
	return runSlotCommand(path, argv, append(env, slotEnv+"="+held.ID()))
}

func slotFailure(err error) error {
	if errors.Is(err, slot.ErrUnsupported) {
		return slotUsage("slot: %w", err)
	}
	return fmt.Errorf("slot: %w", err)
}

// runSlotCommand runs argv on this process's own stdio and returns its exit
// status as this process's.
func runSlotCommand(path string, argv, env []string) error {
	// No context: a cancelled one would SIGKILL the command, and signals are
	// passed on below instead.
	cmd := osexec.Command(path, argv[1:]...) //nolint:gosec,noctx // G204: running the caller's command is the point of the verb; noctx: see above
	cmd.Args[0] = argv[0]
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	stop, err := startRelayed(cmd)
	if err != nil {
		return fmt.Errorf("slot run: start the command: %w", termsafe.Error(err))
	}
	err = cmd.Wait()
	stop()
	if err == nil {
		return nil
	}
	var exitErr *osexec.ExitError
	if !errors.As(err, &exitErr) {
		return fmt.Errorf("slot run: wait for the command: %w", termsafe.Error(err))
	}
	code := exitErr.ExitCode()
	if code < 0 {
		code = signalExitCode(exitErr)
	}
	return newSilentCodedError(code) // the command said what went wrong
}

// slotWaitLine is the one line a waiting caller prints.
func slotWaitLine(st slot.Status, limit int, wait time.Duration, now time.Time) string {
	s := fmt.Sprintf("forgectl slot: waiting up to %s for a slot: %d running (limit %d), %d ahead in line", slotAge(wait), len(st.Running), limit, len(st.Waiting))
	switch {
	case len(st.Waiting) > 0:
		s += "; next ahead: " + slotWho(st.Waiting[len(st.Waiting)-1], now)
	case len(st.Running) > 0:
		s += "; longest running: " + slotWho(st.Running[0], now)
	}
	return s
}

func slotWho(e slot.Entry, now time.Time) string {
	program := e.Program
	if program == "" {
		program = "unknown"
	}
	s := fmt.Sprintf("%s (pid %d", termsafe.SafeLineMax(program, 40), e.PID)
	if e.Dir != "" {
		s += " in " + termsafe.SafePathMax(e.Dir, slotDirRunes)
	}
	if !e.Since.IsZero() {
		s += ", " + slotAge(now.Sub(e.Since))
	}
	return s + ")"
}

func slotAge(d time.Duration) string { return max(d, 0).Round(time.Second).String() }

func newSlotLsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "Show who holds a slot and who waits for one",
		Long: `ls prints the callers that hold a slot, longest first, then the ones waiting,
in line order. --json prints {"default_max", "running", "waiting"}, where each
caller is {"pid", "program", "dir", "since"}: since is when it got its slot, or
when it joined the line. A command's arguments are never recorded or shown.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			line, err := slotLine()
			if err != nil {
				return slotFailure(err)
			}
			st, err := line.Status(cmd.Context())
			if err != nil {
				return slotFailure(err)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, slotReport{
					DefaultMax: slot.DefaultMax(),
					Running:    append([]slot.Entry{}, st.Running...),
					Waiting:    append([]slot.Entry{}, st.Waiting...),
				})
			}
			now := time.Now()
			if _, err := fmt.Fprintf(out, "%d running, %d waiting (default limit %d)\n", len(st.Running), len(st.Waiting), slot.DefaultMax()); err != nil {
				return err
			}
			for _, e := range st.Running {
				if _, err := fmt.Fprintln(out, "running  "+slotWho(e, now)); err != nil {
					return err
				}
			}
			for _, e := range st.Waiting {
				if _, err := fmt.Fprintln(out, "waiting  "+slotWho(e, now)); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the line as JSON")
	return cmd
}

// slotReport is `slot ls --json`.
type slotReport struct {
	DefaultMax int          `json:"default_max"`
	Running    []slot.Entry `json:"running"`
	Waiting    []slot.Entry `json:"waiting"`
}
