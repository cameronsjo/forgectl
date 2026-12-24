// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ScheduleConfig is the [schedule] section: the recurring jobs
// `forgectl schedule` runs (forgectl#1542).
type ScheduleConfig struct {
	Jobs []ScheduleJob `toml:"job"`
}

// ScheduleJob is one [[schedule.job]] block. Command is an argv array, never
// a shell string.
type ScheduleJob struct {
	Name    string   `toml:"name"`
	Command []string `toml:"command"`
	// Exactly one of Every ("12h", "7d") and At ("03:00", "sun 03:00").
	Every string `toml:"every"`
	At    string `toml:"at"`
	// Dir is absolute or starts with "~/"; empty is the home directory.
	Dir            string `toml:"dir"`
	TimeoutSeconds int    `toml:"timeout_seconds"`
	// Destructive marks a job that deletes. It runs with DryRunFlag appended
	// until Enabled is true.
	Destructive bool   `toml:"destructive"`
	DryRunFlag  string `toml:"dry_run_flag"`
	Enabled     bool   `toml:"enabled"`
}

const (
	scheduleDefaultTimeout = time.Hour
	// ScheduleMaxTimeoutSeconds is the longest a run may take.
	ScheduleMaxTimeoutSeconds = 24 * 60 * 60
	// ScheduleTick is how often the installed agent looks for due jobs, and
	// so the shortest interval a job can ask for.
	ScheduleTick        = 5 * time.Minute
	scheduleMaxInterval = 366 * 24 * time.Hour
)

var (
	scheduleNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	scheduleDaysRe   = regexp.MustCompile(`^([0-9]{1,4})([dw])$`)
	scheduleClockRe  = regexp.MustCompile(`^([0-9]{2}):([0-9]{2})$`)
	scheduleWeekdays = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	// sh, bash, zsh, dash, ash, ksh, mksh, csh, tcsh, fish, and bash-5.2.
	scheduleShellRe = regexp.MustCompile(`^(ba|z|da|a|k|mk|pdk|c|tc|fi)?sh[-.0-9]*$`)
)

// ValidScheduleName reports whether s can name a job, and so a log file.
func ValidScheduleName(s string) bool { return scheduleNameRe.MatchString(s) }

// Validate reports the first invalid job, or an unknown key anywhere under
// [schedule]: a misspelled `enabled` or `destructive` must not decide by its
// absence whether a job deletes. unknown is Config.scheduleUnknown.
func (sc ScheduleConfig) Validate(unknown []string) error {
	if len(unknown) > 0 {
		return fmt.Errorf("[schedule]: unknown key %s", quoteConfigValue(unknown[0]))
	}
	seen := map[string]bool{}
	for i, j := range sc.Jobs {
		label := fmt.Sprintf("[[schedule.job]] #%d", i+1)
		if !ValidScheduleName(j.Name) {
			return fmt.Errorf("%s: name %s must be 1 to 40 of a-z, 0-9 and '-', starting with a letter or digit", label, quoteConfigValue(j.Name))
		}
		label += " (" + j.Name + ")"
		if seen[j.Name] {
			return fmt.Errorf("%s: another job already has this name", label)
		}
		seen[j.Name] = true
		if err := j.validate(); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
	}
	return nil
}

func (j ScheduleJob) validate() error {
	if len(j.Command) == 0 || strings.TrimSpace(j.Command[0]) == "" {
		return errors.New("command is empty: name the program as its first element")
	}
	for i, arg := range j.Command {
		if badScheduleText(arg) {
			return fmt.Errorf("command element %d holds a control character or is not UTF-8", i+1)
		}
	}
	// A relative path would depend on dir, which is easy to misread; a bare
	// name is looked up on PATH.
	if p := j.Command[0]; strings.Contains(p, "/") && !filepath.IsAbs(p) && !strings.HasPrefix(p, "~/") {
		return errors.New("command's program must be a name on PATH, an absolute path, or start with ~/")
	}
	if _, err := j.When(); err != nil {
		return err
	}
	if j.Dir != "" && !filepath.IsAbs(j.Dir) && j.Dir != "~" && !strings.HasPrefix(j.Dir, "~/") || badScheduleText(j.Dir) {
		return fmt.Errorf("dir %s must be an absolute path or start with ~/", quoteConfigValue(j.Dir))
	}
	if j.TimeoutSeconds < 0 || j.TimeoutSeconds > ScheduleMaxTimeoutSeconds {
		return fmt.Errorf("timeout_seconds %d is out of range: use 0 (the default) up to %d", j.TimeoutSeconds, ScheduleMaxTimeoutSeconds)
	}
	return j.validateDryRun()
}

func (j ScheduleJob) validateDryRun() error {
	switch {
	case !j.Destructive && j.Enabled:
		return errors.New("enabled applies only with destructive = true; remove the job to stop it")
	case !j.Destructive && j.DryRunFlag != "":
		return errors.New("dry_run_flag applies only with destructive = true")
	case j.Destructive && j.DryRunFlag == "" && !j.Enabled:
		return errors.New("a destructive job needs a dry_run_flag to run until enabled = true")
	case j.DryRunFlag == "":
		return nil
	case !strings.HasPrefix(j.DryRunFlag, "-") || strings.Trim(j.DryRunFlag, "-") == "" || badScheduleText(j.DryRunFlag):
		return fmt.Errorf("dry_run_flag %s must be one flag, such as \"--dry-run\"", quoteConfigValue(j.DryRunFlag))
	}
	// The flag goes last. Where the program would not read it as a flag, the
	// "dry" run would delete for real, so refuse.
	const wontReach = "dry_run_flag is added at the end of command, where it would not take effect: "
	shell, env := false, false
	for _, arg := range j.Command {
		base := filepath.Base(arg)
		long := strings.HasPrefix(arg, "--")
		short := strings.HasPrefix(arg, "-") && !long
		switch {
		case arg == "--":
			return errors.New(wontReach + "command holds a --")
		case scheduleShellRe.MatchString(base):
			shell = true
		case base == "env":
			env = true
		case shell && (short && strings.Contains(arg, "c") || strings.HasPrefix(arg, "--command")):
			return errors.New(wontReach + "command runs a shell's -c string; put the script in a file")
		case env && !shell && (short && strings.Contains(arg, "S") || strings.HasPrefix(arg, "--split-string")):
			return errors.New(wontReach + "command uses env -S; write the words as separate elements")
		}
	}
	return nil
}

// badScheduleText reports text that cannot be in an argv, a plist or a log
// line: a control character is a paste accident.
func badScheduleText(s string) bool {
	return !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0
}

// DryRun reports whether the job's scheduled runs are dry runs.
func (j ScheduleJob) DryRun() bool { return j.Destructive && !j.Enabled }

// Argv is the command a run executes.
func (j ScheduleJob) Argv(dryRun bool) []string {
	argv := append([]string(nil), j.Command...)
	if dryRun {
		argv = append(argv, j.DryRunFlag)
	}
	return argv
}

// Timeout is the longest one run may take.
func (j ScheduleJob) Timeout() time.Duration {
	if j.TimeoutSeconds == 0 {
		return scheduleDefaultTimeout
	}
	return time.Duration(j.TimeoutSeconds) * time.Second
}

// ScheduleWhen is a parsed every or at.
type ScheduleWhen struct {
	every        time.Duration
	hour, minute int
	days         [7]bool
}

// When parses the job's schedule.
func (j ScheduleJob) When() (ScheduleWhen, error) {
	switch {
	case j.Every != "" && j.At != "", j.Every == "" && j.At == "":
		return ScheduleWhen{}, errors.New(`set exactly one of every = "7d" and at = "sun 03:00"`)
	case j.Every != "":
		return parseEvery(j.Every)
	}
	return parseAt(j.At)
}

func parseEvery(s string) (ScheduleWhen, error) {
	var d time.Duration
	var err error
	if m := scheduleDaysRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1]) // at most four digits
		d = time.Duration(n) * 24 * time.Hour
		if m[2] == "w" {
			d *= 7
		}
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d < ScheduleTick || d > scheduleMaxInterval {
		return ScheduleWhen{}, fmt.Errorf("every %s must be a duration from 5m to 366d, such as \"30m\", \"12h\" or \"7d\"", quoteConfigValue(s))
	}
	return ScheduleWhen{every: d}, nil
}

func parseAt(s string) (ScheduleWhen, error) {
	bad := fmt.Errorf("at %s must be a time, or weekdays and a time, such as \"03:00\", \"sun 03:00\" or \"mon,thu 09:30\"", quoteConfigValue(s))
	var w ScheduleWhen
	clock := s
	if days, rest, ok := strings.Cut(s, " "); ok {
		clock = rest
		for _, d := range strings.Split(days, ",") {
			i := weekdayIndex(d)
			if i < 0 {
				return ScheduleWhen{}, bad
			}
			w.days[i] = true
		}
	} else {
		w.days = [7]bool{true, true, true, true, true, true, true}
	}
	m := scheduleClockRe.FindStringSubmatch(clock)
	if m == nil {
		return ScheduleWhen{}, bad
	}
	w.hour, _ = strconv.Atoi(m[1])
	w.minute, _ = strconv.Atoi(m[2])
	if w.hour > 23 || w.minute > 59 {
		return ScheduleWhen{}, bad
	}
	return w, nil
}

func weekdayIndex(s string) int {
	for i, d := range scheduleWeekdays {
		if strings.EqualFold(s, d) {
			return i
		}
	}
	return -1
}

// Next is the first slot after t, in t's location.
func (w ScheduleWhen) Next(t time.Time) time.Time {
	if w.every > 0 {
		return t.Add(w.every)
	}
	// Eight days: today's slot may have passed on the only weekday set.
	for i := 0; i <= 7; i++ {
		slot := time.Date(t.Year(), t.Month(), t.Day()+i, w.hour, w.minute, 0, 0, t.Location())
		if slot.After(t) && w.days[time.Date(t.Year(), t.Month(), t.Day()+i, 12, 0, 0, 0, t.Location()).Weekday()] {
			return slot
		}
	}
	return time.Time{} // unreachable: a parsed at has at least one weekday
}

// dueSlack lets an interval job start a little early. The agent looks every
// ScheduleTick, give or take a second, so an exact comparison would make an
// every = "5m" job miss each second look. An at job gets none: starting
// before its slot would leave the slot itself still to come.
const dueSlack = time.Minute

// Due reports whether a job last started (or first seen) at base should start
// at now.
func (w ScheduleWhen) Due(base, now time.Time) bool {
	if w.every > 0 {
		now = now.Add(dueSlack)
	}
	return !w.Next(base).After(now)
}

// ScheduleJobs returns the [[schedule.job]] entries once the whole section
// validates, so no caller acts on a half-valid list.
func (c Config) ScheduleJobs() ([]ScheduleJob, error) {
	if err := c.Schedule.Validate(c.scheduleUnknown); err != nil {
		return nil, err
	}
	return c.Schedule.Jobs, nil
}

// ScheduleFileError says why the jobs in the file LoadPath read must not run:
// the same verdict BinaryFileError gives, since a job is a command to run. It
// was decided from the descriptor LoadPath read.
func (c Config) ScheduleFileError() error {
	if c.fileTrust == nil {
		return nil
	}
	return fmt.Errorf("[[schedule.job]] is not trusted, so no job runs: %w; make the file yours and run `chmod go-w` on it", c.fileTrust)
}

// ScheduleDir is where forgectl keeps the jobs' state and logs.
func ScheduleDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "schedule"), nil
}
