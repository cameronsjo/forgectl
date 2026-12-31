// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package config

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/redact"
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
	Dir            string            `toml:"dir"`
	Env            map[string]string `toml:"env"`
	TimeoutSeconds int               `toml:"timeout_seconds"`
	// Destructive marks a job that deletes. Until Enabled is true, its runs
	// execute DryRunCommand, a whole argv, instead of Command. forgectl never
	// edits either: it cannot know which program would read an added flag.
	Destructive   bool     `toml:"destructive"`
	DryRunCommand []string `toml:"dry_run"`
	Enabled       bool     `toml:"enabled"`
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
	scheduleNameRe   = lazyregexp.New(`^[a-z0-9][a-z0-9-]{0,39}$`)
	scheduleEnvKeyRe = lazyregexp.New(`^[A-Za-z_][A-Za-z0-9_]*$`)
	scheduleDaysRe   = lazyregexp.New(`^([0-9]{1,4})([dw])$`)
	scheduleClockRe  = lazyregexp.New(`^([0-9]{2}):([0-9]{2})$`)
	scheduleWeekdays = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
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
	if err := validateScheduleArgv("command", j.Command); err != nil {
		return err
	}
	if _, err := j.When(); err != nil {
		return err
	}
	if j.Dir != "" && !filepath.IsAbs(j.Dir) && j.Dir != "~" && !strings.HasPrefix(j.Dir, "~/") || badScheduleText(j.Dir) {
		return fmt.Errorf("dir %s must be an absolute path or start with ~/", quoteConfigValue(j.Dir))
	}
	if err := validateScheduleEnv(j.Env); err != nil {
		return err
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
	case !j.Destructive && j.DryRunCommand != nil:
		return errors.New("dry_run applies only with destructive = true")
	case j.DryRunCommand == nil && j.Destructive && !j.Enabled:
		return errors.New("a destructive job needs dry_run, the whole command to run instead until enabled = true")
	case j.DryRunCommand == nil:
		return nil
	case slices.Equal(j.DryRunCommand, j.Command):
		return errors.New("dry_run is the same as command, so a dry run would delete for real")
	}
	return validateScheduleArgv("dry_run", j.DryRunCommand)
}

// validateScheduleArgv checks the argv set by key.
func validateScheduleArgv(key string, argv []string) error {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return fmt.Errorf("%s is empty: name the program as its first element", key)
	}
	for i, arg := range argv {
		if badScheduleText(arg) {
			return fmt.Errorf("%s element %d holds a control character or is not UTF-8", key, i+1)
		}
		// Run as it is, the program would get the marker for its argument.
		if strings.Contains(arg, redact.ArgMarker) {
			return fmt.Errorf("%s element %d holds %s, which `forgectl schedule import` prints in place of an argument it withheld; put the real one back, from the original entry", key, i+1, redact.ArgMarker)
		}
	}
	// A relative path would depend on dir, which is easy to misread; a bare
	// name is looked up on PATH.
	if p := argv[0]; strings.Contains(p, "/") && !filepath.IsAbs(p) && !strings.HasPrefix(p, "~/") {
		return fmt.Errorf("%s's program must be a name on PATH, an absolute path, or start with ~/", key)
	}
	return nil
}

func validateScheduleEnv(env map[string]string) error {
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if !scheduleEnvKeyRe.MatchString(k) {
			return fmt.Errorf("env key %s must start with an ASCII letter or '_' and contain only ASCII letters, digits, and '_'", quoteConfigValue(k))
		}
		v := env[k]
		if badScheduleText(v) {
			return fmt.Errorf("env %s holds a control character or is not UTF-8", k)
		}
		if strings.Contains(v, redact.ArgMarker) {
			return fmt.Errorf("env %s holds %s, which `forgectl schedule import` prints in place of a withheld value; put the real one back", k, redact.ArgMarker)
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

// Argv is a copy of the command a run executes.
func (j ScheduleJob) Argv(dryRun bool) []string {
	if dryRun {
		return slices.Clone(j.DryRunCommand)
	}
	return slices.Clone(j.Command)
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

// Next is the first slot after t, in t's location. A slot the clocks skip is
// the first time after the gap.
func (w ScheduleWhen) Next(t time.Time) time.Time {
	if w.every > 0 {
		return t.Add(w.every)
	}
	// Eight days: today's slot may have passed on the only weekday set.
	for i := 0; i <= 7; i++ {
		// UTC skips no time, so it holds the date and time asked for.
		want := time.Date(t.Year(), t.Month(), t.Day()+i, w.hour, w.minute, 0, 0, time.UTC)
		if slot := localSlot(want, t.Location()); slot.After(t) && w.days[want.Weekday()] {
			return slot
		}
	}
	return time.Time{} // unreachable: a parsed at has at least one weekday
}

// localSlot is the time in loc whose clock reads as want's does or, when the
// clocks skip that reading, the moment they changed. For a skipped reading
// time.Date gives a time before or after the gap and does not say which: 02:30
// can become 01:30, before the time the job names.
func localSlot(want time.Time, loc *time.Location) time.Time {
	slot := time.Date(want.Year(), want.Month(), want.Day(), want.Hour(), want.Minute(), 0, 0, loc)
	reads := time.Date(slot.Year(), slot.Month(), slot.Day(), slot.Hour(), slot.Minute(), 0, 0, time.UTC)
	before, after := slot.ZoneBounds()
	switch {
	case reads.Before(want) && !after.IsZero():
		return after
	case reads.After(want) && !before.IsZero():
		return before
	}
	return slot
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

// CheckScheduleFile refuses a config file others can write when sc, its
// [schedule] section, declares a job. Every writer replaces config.toml with a
// private file, so rewriting such a file would make its jobs trusted at the
// next load.
func CheckScheduleFile(path string, sc ScheduleConfig) error {
	if len(sc.Jobs) == 0 {
		return nil
	}
	_, trust, err := readPathTrust(path)
	if err != nil {
		return err
	}
	if trust != nil {
		return fmt.Errorf("not rewriting a config that declares [[schedule.job]] and that others can write: %w; check that the jobs are yours, then make the file yours and run `chmod go-w` on it", trust)
	}
	return nil
}

// ScheduleDir is where forgectl keeps the jobs' state and logs.
func ScheduleDir() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "schedule"), nil
}
