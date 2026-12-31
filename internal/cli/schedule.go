// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/schedule"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// scheduleModule declares `schedule`: the recurring jobs in [schedule], run by
// one agent per machine. See docs/commands/schedule.md.
var scheduleModule = module.Manifest{
	Name:      "schedule",
	Tier:      module.TierExtension,
	ConfigKey: "schedule",
	New:       newScheduleCmd,
}

// Seams for tests: none may reach this machine's launchd, systemd, crontab or
// config directory.
var (
	scheduleAgent      = schedule.DefaultAgent
	scheduleExecutable = os.Executable
	scheduleLookPath   = osexec.LookPath
	scheduleNow        = time.Now
)

func scheduleUsage(err error) error {
	return withJSONUsageCode(WithExitCode(err, classExit(classUsage)))
}

func newScheduleCmd(deps module.Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Run recurring machine jobs declared in config.toml",
		Long: `schedule runs the [[schedule.job]] entries in config.toml from one agent per
machine, instead of a script and a LaunchAgent (or crontab line) per chore:

  [[schedule.job]]
  name = "prune-notes"
  command = ["prune-notes", "/abs/notes"]   # argv, no shell
  at = "sun 03:00"                          # local time; or every = "7d"
  destructive = true                        # deletes things, so it runs this
  dry_run = ["prune-notes", "/abs/notes", "--dry-run"]   # until enabled = true

  forgectl schedule list         each job: command, last run, exit code, next run
  forgectl schedule run NAME     run one now
  forgectl schedule log NAME     what it printed
  forgectl schedule install      install the agent (launchd, or a systemd user timer)
  forgectl schedule import       show LaunchAgents and crontab entries as jobs to declare

The agent looks for due jobs every five minutes and runs them one at a time.
A job whose slot passed while the machine slept runs once when it wakes. A job
that is new to this machine waits for its first slot.`,
		Args:          safeRootArgs,
		RunE:          showRootHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.SuggestionsMinimumDistance = 2
	cmd.AddCommand(newScheduleListCmd(deps), newScheduleRunCmd(deps), newScheduleTickCmd(deps), newScheduleLogCmd(deps),
		newScheduleInstallCmd(deps), newScheduleUninstallCmd(deps), newScheduleImportCmd(deps))
	return cmd
}

// scheduleSetup is what every verb that reads the jobs starts from.
func scheduleSetup(deps module.Deps) ([]config.ScheduleJob, schedule.Agent, error) {
	jobs, err := deps.Cfg.ScheduleJobs()
	if err != nil {
		return nil, schedule.Agent{}, scheduleUsage(err)
	}
	agent, err := scheduleAgent(deps.Runner)
	if err != nil {
		return nil, schedule.Agent{}, scheduleUsage(fmt.Errorf("locate the schedule: %w", termsafe.Error(err)))
	}
	return jobs, agent, nil
}

// scheduleRunner runs jobs with the agent's PATH, so one that works by hand
// works from the agent too.
func scheduleRunner(agent schedule.Agent, out io.Writer) (schedule.Runner, error) {
	if exe, err := scheduleExecutable(); err == nil {
		agent.Program = exe
	}
	if err := os.Setenv("PATH", agent.Path()); err != nil {
		return schedule.Runner{}, err
	}
	return schedule.Runner{Store: agent.Store, Jobs: readScheduleJobs, Guard: scheduleSignals, Home: agent.Home, Now: scheduleNow, Out: out}, nil
}

// readScheduleJobs reads the jobs to run from config.toml as it is now. It
// refuses a file someone else could have written: a job is a command.
func readScheduleJobs() ([]config.ScheduleJob, error) {
	path, err := config.ConfigPath()
	if err != nil {
		return nil, scheduleUsage(termsafe.Error(err))
	}
	cfg := config.LoadPath(path)
	if err := cfg.DecodeError(); err != nil {
		return nil, scheduleUsage(err)
	}
	jobs, err := cfg.ScheduleJobs()
	if err != nil {
		return nil, scheduleUsage(err)
	}
	if err := cfg.ScheduleFileError(); err != nil && len(jobs) > 0 {
		return nil, scheduleUsage(err)
	}
	return jobs, nil
}

// scheduleSignals ends ctx on a signal that would otherwise kill forgectl and
// leave the job running with nobody to record it.
func scheduleSignals(ctx context.Context) (context.Context, context.CancelFunc) {
	// Caught, not ignored: a job would inherit an ignored SIGPIPE. Nothing
	// reads the channel; a write to a closed pipe then just fails.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return ctx, func() { stop(); signal.Stop(pipe) }
}

func newScheduleTickCmd(deps module.Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "tick",
		Short: "Run the jobs that are due (what the agent runs)",
		Long: `tick runs every due job, one at a time in config order, and prints a line for
each. The agent runs it every five minutes; on a system with no agent support,
run it from your own scheduler.

It exits 0 when it could do its work, also when a job failed: the failure is
recorded, and ` + "`schedule list`" + ` and ` + "`forgectl doctor`" + ` show it.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			rotateHookLog(agent.Store.AgentLogPath())
			r, err := scheduleRunner(agent, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			return r.Tick(cmd.Context())
		},
	}
}

func newScheduleRunCmd(deps module.Deps) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "run <name>",
		Short: "Run one job now",
		Long: `run starts one job now, whatever its schedule says. The run counts as the
job's last one, so its next slot is counted from now. It gets the PATH the
agent gives, not your shell's.

It prints the job's output as ` + "`schedule log`" + ` does, a line at a time: control
sequences are escaped, a long line is cut, and a line that looks like it holds
a credential is withheld. After a line over 1 MiB, the rest is only in the log.

A destructive job that is not enabled runs as a dry run here too. --dry-run
runs the dry_run command of an enabled one, which does not count as its last run. If
another job is running, run waits.

Exit 0 when the job succeeds and 1 when it does not; ` + "`schedule list`" + ` has the
job's own exit code. 2 means nothing ran.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			r, err := scheduleRunner(agent, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			st, err := r.RunNow(cmd.Context(), args[0], dryRun, func() {
				fmt.Fprintln(cmd.ErrOrStderr(), "forgectl schedule: waiting for another job to finish") //nolint:errcheck // a diagnostic
			})
			if errors.Is(err, schedule.ErrNoJob) || errors.Is(err, schedule.ErrNoDryRun) {
				return scheduleUsage(fmt.Errorf("%s: %w", termsafe.QuoteArgMax(args[0], 0), err))
			}
			if err != nil {
				return err
			}
			if st.Outcome != schedule.OutcomeOK {
				return WithExitCode(errors.New("job "+schedule.Describe(args[0], st)), classExit(classFailed))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "run its dry_run command even when it is enabled")
	return cmd
}

// scheduleJobDTO is one job in `schedule list --json`.
type scheduleJobDTO struct {
	Name     string   `json:"name"`
	Schedule string   `json:"schedule"`
	Command  []string `json:"command"`
	Dir      string   `json:"dir"`
	Mode     string   `json:"mode"`
	// The last run; null until there is one. Exit is null while it runs and
	// when the command did not exit by itself.
	LastStart *time.Time `json:"last_start"`
	LastEnd   *time.Time `json:"last_end"`
	LastMode  string     `json:"last_mode"`
	Trigger   string     `json:"trigger"`
	Outcome   string     `json:"outcome"`
	Exit      *int       `json:"exit"`
	Next      *time.Time `json:"next"`
	Overdue   bool       `json:"overdue"`
	Log       string     `json:"log"`
}

type scheduleListDTO struct {
	Agent schedule.AgentStatus `json:"agent"`
	Jobs  []scheduleJobDTO     `json:"jobs"`
}

func scheduleMode(dryRun bool) string {
	if dryRun {
		return "dry-run"
	}
	return "live"
}

func newScheduleListDTO(s schedule.JobStatus, store schedule.Store) scheduleJobDTO {
	optional := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		t = t.UTC()
		return &t
	}
	d := scheduleJobDTO{
		Name: s.Job.Name, Schedule: schedule.When(s.Job), Mode: scheduleMode(s.Job.DryRun()), Dir: s.Job.Dir,
		Command:   schedule.ShownArgv(s.Job.Argv(s.Job.DryRun())),
		LastStart: optional(s.State.LastStart), LastEnd: optional(s.State.LastEnd), Next: optional(s.Next),
		Trigger: s.State.Trigger, Outcome: string(s.State.Outcome), Overdue: s.Overdue, Log: store.LogPath(s.Job.Name),
	}
	if d.Dir == "" {
		d.Dir = "~"
	}
	if d.LastStart != nil {
		d.LastMode = scheduleMode(s.State.DryRun)
		if s.State.Exit >= 0 {
			d.Exit = &s.State.Exit
		}
	}
	return d
}

func newScheduleListCmd(deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show each job: command, schedule, last run, exit code, next run",
		Long: `list shows the declared jobs and whether the agent that runs them is in place.
The command is the one that will run: dry_run while that applies.
An argument that looks like a credential shows as [redacted-arg]. Hiding is
best effort: a password in a form forgectl does not know is printed as it is.

--json prints {"agent": {"kind", "installed", "loaded", "path"}, "jobs": [...]},
where each job is {"name", "schedule", "command", "dir", "mode", "last_start",
"last_end", "last_mode", "trigger", "outcome", "exit", "next", "overdue", "log"}.
mode is "live" or "dry-run". outcome is "" before the first run, then
"running", "ok", "failed", "timeout" or "interrupted". next is null until the
agent has seen the job.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			jobs, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			states, err := agent.Store.Load()
			if err != nil {
				return err
			}
			statuses, err := schedule.Statuses(jobs, states, scheduleNow())
			if err != nil {
				return err
			}
			list := scheduleListDTO{Agent: agent.Status(cmd.Context()), Jobs: make([]scheduleJobDTO, 0, len(jobs))}
			for _, s := range statuses {
				list.Jobs = append(list.Jobs, newScheduleListDTO(s, agent.Store))
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			return printScheduleList(cmd.OutOrStdout(), list)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"agent","jobs"} as JSON`)
	return cmd
}

func printScheduleList(out io.Writer, l scheduleListDTO) error {
	agent := "agent: " + l.Agent.Kind + ", installed and loaded"
	switch {
	case !l.Agent.Supported():
		agent = "agent: none for this system; run `forgectl schedule tick` from your own scheduler"
	case !l.Agent.Installed:
		agent = "agent: not installed, so nothing runs by itself; run `forgectl schedule install`"
	case !l.Agent.Loaded:
		agent = "agent: installed but not loaded, so nothing runs by itself; run `forgectl schedule install`"
	}
	lines := []string{agent}
	if len(l.Jobs) == 0 {
		lines = append(lines, "no jobs: declare a [[schedule.job]] in config.toml, or see `forgectl schedule import`")
	}
	local := func(t *time.Time) string { return t.Local().Format("Mon 2006-01-02 15:04") }
	for _, j := range l.Jobs {
		last := "never"
		if j.LastStart != nil {
			last = local(j.LastStart) + ", " + j.Outcome
			if j.Exit != nil {
				last += fmt.Sprintf(" (exit %d)", *j.Exit)
			}
			if j.LastMode == "dry-run" {
				last += ", dry run"
			}
		}
		next := "after the agent first sees it"
		if j.Next != nil {
			next = local(j.Next)
			if j.Overdue {
				next += ", overdue"
			}
		}
		lines = append(lines, "",
			fmt.Sprintf("%s  %s  %s", j.Name, j.Schedule, j.Mode),
			scheduleCommandLine(j.Command),
			"  last: "+last,
			"  next: "+next)
	}
	return printSafeLines(out, lines)
}

// scheduleCommandLine shows the argv a job runs, whole: the row is how an
// operator checks what will run unattended, so a cut could hide its end.
func scheduleCommandLine(argv []string) string { return "  runs: " + termsafe.QuoteArgv(argv) }

// printSafeLines prints each line escaped and, for the same reason, not cut.
func printSafeLines(out io.Writer, lines []string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, termsafe.SafeLine(line)); err != nil {
			return err
		}
	}
	return nil
}

// scheduleLogTail bounds how much of a log `schedule log` reads.
const scheduleLogTail = 1 << 20

func newScheduleLogCmd(deps module.Deps) *cobra.Command {
	var lines int
	cmd := &cobra.Command{
		Use:   "log <name>",
		Short: "Print the end of a job's log",
		Long: `log prints the last lines a job wrote, over all its runs; each run starts and
ends with a === line. Control sequences are escaped, and a line that looks
like it holds a credential is withheld. The whole log is the file ` + "`schedule\nlist --json`" + ` names.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if lines < 1 {
				return scheduleUsage(errors.New("schedule log: --lines must be at least 1"))
			}
			jobs, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(jobs, func(j config.ScheduleJob) bool { return j.Name == args[0] })
			if i < 0 {
				return scheduleUsage(fmt.Errorf("%s: %w", termsafe.QuoteArgMax(args[0], 0), schedule.ErrNoJob))
			}
			job := jobs[i]
			text, err := readTail(agent.Store.LogPath(job.Name), scheduleLogTail)
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s has not run yet", job.Name)
			}
			if err != nil {
				return termsafe.Error(err)
			}
			// Redacted before the cut to --lines, so a key block that starts
			// above the first line shown is still recognized.
			all := strings.Split(strings.TrimSuffix(redact.Stdout(text), "\n"), "\n")
			for _, line := range all[max(0, len(all)-lines):] {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), safeText(line)); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", 100, "print this many lines")
	return cmd
}

// readTail reads at most limit bytes from the end of path, from a line start.
func readTail(path string, limit int64) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a validated job name under forgectl's own directory
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	start := max(0, fi.Size()-limit)
	data, err := io.ReadAll(io.NewSectionReader(f, start, limit))
	text := string(data)
	if start > 0 {
		_, text, _ = strings.Cut(text, "\n")
	}
	return text, err
}

// scheduleProgram is the forgectl path the agent will run. Linux reports the
// running binary with symlinks resolved, which for a Homebrew install is a
// versioned path the next upgrade deletes, so the forgectl on PATH is used
// when it is the same file.
func scheduleProgram() (string, error) {
	exe, err := scheduleExecutable()
	if err != nil {
		return "", fmt.Errorf("locate this forgectl binary: %w", termsafe.Error(err))
	}
	if onPath, err := scheduleLookPath("forgectl"); err == nil && filepath.IsAbs(onPath) {
		a, aerr := os.Stat(onPath)
		b, berr := os.Stat(exe)
		if aerr == nil && berr == nil && os.SameFile(a, b) {
			exe = onPath
		}
	}
	return exe, resume.CheckAgentBinary(exe)
}

func newScheduleInstallCmd(deps module.Deps) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install the one agent that runs due jobs (launchd or systemd)",
		Long: `install puts one agent in place that runs ` + "`forgectl schedule tick`" + ` every five
minutes: a LaunchAgent on macOS, a systemd user timer on Linux. Run it once
per machine; adding or changing a job needs no new install. It is safe to
repeat, and needed again if forgectl moves.

Jobs run with a PATH of ~/.local/bin, ~/bin, the Homebrew and /usr/local bin
directories, and the system's, not your shell's. On Linux a user timer runs
only while you are logged in, unless ` + "`loginctl enable-linger`" + ` is on.

--dry-run prints the files and writes nothing.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			jobs, agent, err := scheduleSetup(deps)
			if err != nil {
				return err
			}
			if agent.Program, err = scheduleProgram(); err != nil {
				return scheduleUsage(err)
			}
			files, err := agent.Files()
			if err != nil {
				return scheduleUsage(err)
			}
			out := cmd.OutOrStdout()
			if dryRun {
				for _, f := range files {
					text := "# " + f.Path + "\n" + strings.TrimSuffix(string(f.Data), "\n")
					if err := printSafeLines(out, strings.Split(text, "\n")); err != nil {
						return err
					}
				}
				return nil
			}
			warnWritable(cmd.ErrOrStderr(), append([]string{agent.Program}, filepath.SplitList(agent.Path())...))
			outcome, err := agent.Install(cmd.Context())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "%s: %s (%d job(s) declared)\n", outcome, termsafe.QuotePath(files[len(files)-1].Path), len(jobs))
			return err
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the files install would write; write and load nothing")
	return cmd
}

func newScheduleUninstallCmd(deps module.Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Unload and remove the agent; jobs and logs stay",
		// It does not read the jobs, so a bad [schedule] cannot stop it.
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			agent, err := scheduleAgent(deps.Runner)
			if err != nil {
				return scheduleUsage(termsafe.Error(err))
			}
			did, err := agent.Uninstall(cmd.Context())
			if errors.Is(err, schedule.ErrNoAgent) {
				return scheduleUsage(err)
			}
			if err != nil {
				return err
			}
			msg := "removed the schedule agent; no job runs by itself now"
			if !did {
				msg = "not installed; nothing to remove"
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), msg)
			return err
		},
	}
}
