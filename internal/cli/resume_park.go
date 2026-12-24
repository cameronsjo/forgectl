// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// parkOverride lets a cli test replace a park run's seams; nil in production.
var parkOverride func(*resume.ParkRequest)

// unparkWait bounds how long unpark waits for the opened sessions to run.
// Tests shorten it.
var unparkWait = resume.DefaultConfirmWait

// newResumeParkCmd builds `forgectl resume park`.
func newResumeParkCmd(deps module.Deps) *cobra.Command {
	var dryRun bool
	var idle time.Duration
	cmd := &cobra.Command{
		Use:   "park [filter...]",
		Short: "Stop idle Claude Code sessions to free memory, to bring back later",
		Long: `park stops live sessions that are doing nothing, records them as parked, and
closes their panes. ` + "`forgectl resume unpark`" + ` brings them back with their name,
folder and tasks.

  forgectl resume park --idle 2h --dry-run   show what would be parked
  forgectl resume park --idle 2h             park what has been idle for two hours
  forgectl resume park forgectl              park the idle sessions a filter matches

Pass a filter (repo, name, cwd or id), --idle, or both. --idle counts from the
last write to the session's transcript, its subagents' transcripts, or its
status.

A session is stopped only when all of this holds, checked again right before
the stop:

  - its pid is still the claude that registered it, and its status is "idle":
    not in a turn, not waiting on a prompt, no background shell;
  - that claude is in the foreground of a herdr pane or an hc terminal, and its
    input line is empty (a greyed suggestion counts as text);
  - no subagent wrote to its transcript in the last 15 minutes;
  - its transcript has a turn, and ` + "`forgectl resume <id>`" + ` would accept it.

Workers, reviews, sessions with agent terminals under them, sessions that two
processes run, and the session this command runs in are never parked. park does
not wait: a session that fails a check is reported as skipped and keeps running.

The stop is SIGTERM, after the same capture as ` + "`resume snapshot`" + `. The pane is then
closed, unless its shell still runs something in the background.

Claude Code deletes old transcripts on its own schedule (cleanupPeriodDays),
and a parked session cannot come back after that.

Exit 0 when every selected session was parked, or was skipped under --idle.
Exit 1 when a filter matched no running session, a stop failed, the run was
interrupted, or a session was skipped without --idle. Exit 2 on bad usage.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, filters []string) error {
			if err := checkFilters(filters); err != nil {
				return err
			}
			switch {
			case cmd.Flags().Changed("idle") && idle <= 0:
				return WithExitCode(errors.New("--idle must be positive, such as 2h"), exitUsage)
			case len(filters) == 0 && idle <= 0:
				return WithExitCode(errors.New("say which sessions to park: a filter, or --idle 2h for all that have been idle that long"), exitUsage)
			}
			return runResumePark(cmd, deps, filters, idle, dryRun)
		},
	}
	cmd.Flags().DurationVar(&idle, "idle", 0, "park only sessions with no activity for this long, such as 2h")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what each session's checks say now; stop and close nothing")
	return cmd
}

// checkFilters refuses an empty filter, which matches every session and is
// usually an unset variable.
func checkFilters(filters []string) error {
	if slices.Contains(filters, "") {
		return WithExitCode(errors.New("one of the filters is empty"), exitUsage)
	}
	return nil
}

func runResumePark(cmd *cobra.Command, deps module.Deps, filters []string, idle time.Duration, dryRun bool) error {
	ctx, out := cmdContext(cmd), cmd.OutOrStdout()
	paths, err := resumePaths()
	if err != nil {
		return WithExitCode(fmt.Errorf("locate session records: %w", err), exitFailed)
	}
	req := resume.ParkRequest{
		Paths: paths, Filters: filters, Idle: idle, DryRun: dryRun, HandleSignals: true,
		CheckResume: func(s resume.Session) error {
			return checkTabSession(deps, s, resumeFlags{keepMode: true})
		},
		Progress: func(ev resume.ParkEvent) { printParkEvent(out, ev) },
	}
	if parkOverride != nil {
		parkOverride(&req)
	}
	if req.Env == nil {
		// An hc call starts a core when none runs, so hc is asked only when one
		// answers.
		var hc resume.HCReader
		if hcadapter.CoreStateOf(ctx, os.Getenv) == hcadapter.CoreRunning {
			if a, err := newHcClient(); err == nil {
				hc = a
			}
		}
		req.Env = resume.NewSystemParkEnv(paths, deps.Runner, hc, herdr.NewApp(deps.Runner))
	}
	events, err := resume.Park(ctx, req)
	if errors.Is(err, resume.ErrNoLiveMatch) {
		return WithExitCode(fmt.Errorf("%w; `forgectl resume ls` shows which sessions run", err), exitFailed)
	}
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitFailed)
	}
	if len(events) == 0 {
		_, err := fmt.Fprintf(out, "no running session has been idle for %s\n", idle)
		return err
	}
	counts := map[resume.ParkState]int{}
	for _, ev := range events {
		counts[ev.State]++
	}
	if bad := counts[resume.ParkFailed] + counts[resume.ParkLeft]; bad > 0 {
		return WithExitCode(fmt.Errorf("%d of %d session(s) failed or were not reached — each is listed above", bad, len(events)), exitFailed)
	}
	if n := counts[resume.ParkSkipped]; n > 0 && idle <= 0 {
		return WithExitCode(fmt.Errorf("%d of %d session(s) cannot be parked now — each is listed above", n, len(events)), exitFailed)
	}
	return nil
}

// printParkEvent renders one session's outcome. A failed write is dropped, as
// in printRestartEvent: the run goes on whether or not anyone reads it.
func printParkEvent(out io.Writer, ev resume.ParkEvent) {
	line := fmt.Sprintf("%-8s %s  %s  %s", ev.State, ev.Session.ID, safeName(ev.Session), ev.Detail)
	if ev.Manual != "" {
		line += "; by hand: " + ev.Manual
	}
	_, _ = fmt.Fprintln(out, safeText(line))
}

func cmdContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// scanParked lists every parked session matching filter. The limit is
// ignored: a session parked long ago must not drop off the list.
func scanParked(filter string, _ int) ([]resume.Session, error) {
	paths, err := resumePaths()
	if err != nil {
		return nil, fmt.Errorf("locate session records: %w", err)
	}
	return resume.Scan(paths, resume.Opts{
		Filter: filter, ParkedOnly: true, Limit: max(len(resume.LoadParked(paths.StoreDir)), 1),
	})
}

// newResumeUnparkCmd builds `forgectl resume unpark`.
func newResumeUnparkCmd(deps module.Deps) *cobra.Command {
	var all, dryRun, noDanger bool
	cmd := &cobra.Command{
		Use:   "unpark [filter...] | --all",
		Short: "Bring parked Claude Code sessions back in herdr-app tabs",
		Long: `unpark opens each parked session in a new herdr-app tab, in the folder it ran
in, with its name, tasks and permission mode.

  forgectl resume ls --parked        list the parked sessions
  forgectl resume unpark forgectl    bring back every one a filter matches
  forgectl resume unpark --all       bring them all back

The tabs open as ` + "`forgectl resume <id> <id>`" + ` opens them: in the selected space,
running ` + "`forgectl resume --keep-permission-mode <id>`" + `. Without herdr-app, run
` + "`forgectl resume <id>`" + ` in a terminal instead; that unparks it too, at the next
` + "`resume snapshot`" + `.

Park does not record that a session ran with --no-danger. unpark prints a note
when allow_danger applies in a tab; pass --no-danger to withhold it.

A session leaves the parked list only once its claude runs again, which unpark
waits up to 30 seconds for. One that cannot be resumed is reported and stays
parked, and the others still open.

Exit 0 when every selected session runs again. Exit 1 when a filter matched no
parked session, or a session is still parked. Exit 2 on bad usage.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, filters []string) error {
			if err := checkFilters(filters); err != nil {
				return err
			}
			if all == (len(filters) > 0) {
				return WithExitCode(errors.New("pass either a filter or --all; `forgectl resume ls --parked` lists what is parked"), exitUsage)
			}
			return runResumeUnpark(cmd, deps, filters, resumeFlags{keepMode: true, dryRun: dryRun, noDanger: noDanger})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "bring back every parked session")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print each session and the argv of its tab; open nothing")
	cmd.Flags().BoolVar(&noDanger, "no-danger", false, "turn allow_danger off in the tabs (also "+noDangerEnv+")")
	return cmd
}

func runResumeUnpark(cmd *cobra.Command, deps module.Deps, filters []string, flags resumeFlags) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	paths, err := resumePaths()
	if err != nil {
		return WithExitCode(fmt.Errorf("locate session records: %w", err), exitFailed)
	}
	if !flags.dryRun {
		// Held until each session runs, so two runs cannot start one twice.
		release, err := resume.LockSessions(paths)
		if err != nil {
			return WithExitCode(termsafe.Error(err), exitFailed)
		}
		defer release()
	}
	parked, err := scanParked("", 0)
	if err != nil {
		return WithExitCode(err, exitFailed)
	}
	picked, err := resume.MatchAll(parked, filters)
	if err != nil {
		return WithExitCode(fmt.Errorf("no parked session matched %w; `forgectl resume ls --parked` lists them", err), exitFailed)
	}
	if len(picked) == 0 {
		_, err := fmt.Fprintln(out, "no parked sessions")
		return err
	}

	// Checked one by one, so a session whose folder is gone does not keep the
	// others parked.
	var ready []resume.Session
	for _, s := range picked {
		refusal := resume.CheckTranscript(paths, s.ID, s.Cwd)
		if refusal == nil {
			refusal = checkTabSession(deps, s, flags)
		}
		if refusal != nil {
			_, _ = fmt.Fprintf(errOut, "forgectl: %s stays parked: %s\n", safeName(s), safeText(termsafe.Error(refusal).Error()))
			_, _ = fmt.Fprintf(errOut, "forgectl: to drop it from the list, delete %s\n", safeColumnPath(resume.ParkedPath(paths.StoreDir, s.ID)))
			continue
		}
		ready = append(ready, s)
	}
	// The dry run prints its own danger line per session.
	if !flags.dryRun {
		noteUnparkDanger(errOut, deps, ready, flags)
	}
	refused := len(picked) - len(ready)
	if len(ready) == 0 {
		return WithExitCode(fmt.Errorf("none of %d parked session(s) can be resumed — each is named above", refused), exitFailed)
	}
	opened, openErr := openInHerdr(cmd, deps, ready, flags)
	if flags.dryRun {
		if openErr == nil && refused > 0 {
			openErr = WithExitCode(fmt.Errorf("%d of %d session(s) cannot be resumed", refused, len(picked)), exitFailed)
		}
		return openErr
	}
	waiting, unmarkErr := resume.WaitUnparked(cmdContext(cmd), paths, opened, unparkWait)
	for _, s := range waiting {
		_, _ = fmt.Fprintf(errOut, "forgectl: %s is still listed as parked: claude did not start in its tab within %s; check the tab before trying again\n", safeName(s), unparkWait)
	}
	if openErr != nil {
		return openErr
	}
	if unmarkErr != nil {
		return WithExitCode(fmt.Errorf("the sessions run, but the parked list was not updated: %w", termsafe.Error(unmarkErr)), exitFailed)
	}
	if still := refused + len(waiting); still > 0 {
		return WithExitCode(fmt.Errorf("%d of %d session(s) are still parked", still, len(picked)), exitFailed)
	}
	return nil
}

// noteUnparkDanger names the sessions whose tab gets
// --allow-dangerously-skip-permissions: the parked mark does not say whether
// the session ran with --no-danger.
func noteUnparkDanger(errOut io.Writer, deps module.Deps, sessions []resume.Session, flags resumeFlags) {
	// A variable that does not parse is warned about by openInHerdr.
	envNoDanger, _ := noDangerFromEnv(os.LookupEnv)
	flags.noDanger = flags.noDanger || envNoDanger
	for _, s := range sessions {
		if tabAllowsDanger(deps, s, flags) {
			_, _ = fmt.Fprintf(errOut, "forgectl: %s gets --allow-dangerously-skip-permissions (allow_danger); park does not record whether it ran with --no-danger\n", safeName(s))
		}
	}
}
