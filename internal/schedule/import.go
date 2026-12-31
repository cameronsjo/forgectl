// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Candidate is one existing recurring job forgectl did not declare.
type Candidate struct {
	// ID is a LaunchAgent's label, or "cron:" and a hash of the line.
	ID string
	// Source is the plist path, or "crontab".
	Source string
	// Job is what it would become; Refusal says why it cannot be one.
	Job     config.ScheduleJob
	Refusal string
	// Notes are differences worth knowing before declaring the job.
	Notes []string
}

// Importer reads existing entries. It never edits one: cron, launchd and
// forgectl differ in more ways than it can check, so switching the old entry
// off is left to the user, once the new job has run.
type Importer struct{ Agent Agent }

// Find lists the user's LaunchAgents (macOS) and crontab entries. A source it
// could not read is a note, not an error, so the other one still shows.
func (im Importer) Find(ctx context.Context) (found []Candidate, notes []string) {
	if im.Agent.GOOS == "darwin" {
		plists, err := im.launchAgents(ctx)
		if err != nil {
			notes = append(notes, "LaunchAgents not read: "+err.Error())
		}
		found = append(found, plists...)
	}
	text, err := im.crontab(ctx)
	if err != nil {
		notes = append(notes, "crontab not read: "+err.Error())
	}
	found = append(found, parseCrontab(text)...)
	if im.Agent.GOOS == "linux" && slices.ContainsFunc(found, func(c Candidate) bool { return c.Refusal == "" }) {
		note := im.lingerNote(ctx)
		for i := range found {
			if found[i].Refusal == "" {
				found[i].Notes = append(found[i].Notes, note)
			}
		}
	}
	return found, notes
}

// lingerNote says when a systemd user timer stops, which cron does not.
func (im Importer) lingerNote(ctx context.Context) string {
	const note = "forgectl's user timer stops when you log out, unless linger is on (`loginctl enable-linger`); "
	out, err := im.Agent.Runner.Run(ctx, "loginctl", "show-user", strconv.Itoa(im.Agent.UID), "--property=Linger")
	switch out = strings.TrimSpace(out); {
	case err == nil && out == "Linger=yes":
		return note + "it is on now"
	case err == nil && out == "Linger=no":
		return note + "it is off now"
	}
	return note + "whether it is on now could not be read"
}

// SwitchOff says how to stop the original entry by hand.
func (im Importer) SwitchOff(c Candidate) string {
	if c.Source == "crontab" {
		return "run `crontab -e` and delete the line, or put a # before it"
	}
	unload := termsafe.QuoteArgv([]string{"launchctl", "bootout", fmt.Sprintf("gui/%d/%s", im.Agent.UID, c.ID)})
	return "run `" + unload + "`, then move " + c.Source + " to another directory, or launchd loads it again at the next login"
}

func (im Importer) launchAgents(ctx context.Context) ([]Candidate, error) {
	dir := im.Agent.launchAgentsDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, termsafe.Error(err)
	}
	var out []Candidate
	for _, e := range entries {
		// forgectl's own agents are not chores to import.
		if filepath.Ext(e.Name()) != ".plist" || strings.HasPrefix(e.Name(), "local.forgectl.") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		c := Candidate{ID: strings.TrimSuffix(e.Name(), ".plist"), Source: path}
		if !e.Type().IsRegular() {
			c.Refusal = "it is not a regular file, so another tool manages it"
		} else if text, err := im.Agent.Runner.Run(ctx, "plutil", "-convert", "json", "-o", "-", path); err != nil {
			c.Refusal = "plutil cannot convert it to JSON"
		} else {
			readPlist(&c, []byte(text))
			if c.Refusal == "" && !im.Agent.launchctl().Print(ctx, c.ID).Loaded {
				c.Notes = append(c.Notes, "it is not loaded, so it does not run today; declaring the job starts it")
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// calendarSlot is one StartCalendarInterval entry. Nil is launchd's wildcard.
type calendarSlot struct {
	Minute, Hour, Day, Weekday, Month *int
}

// readPlist fills c.Job from a plist, or says why it cannot. Every key it
// does not know is a refusal: dropping one could change what the job does.
func readPlist(c *Candidate, data []byte) {
	var keys map[string]json.RawMessage
	if json.Unmarshal(data, &keys) != nil {
		c.Refusal = "it does not read as a property list"
		return
	}
	var (
		label, program, dir string
		args                []string
		interval            int
		calendar            []calendarSlot
		runAtLoad           bool
		unknown             []string
	)
	for k, v := range keys {
		var err error
		switch k {
		case "Label":
			err = json.Unmarshal(v, &label)
		case "Program":
			err = json.Unmarshal(v, &program)
		case "ProgramArguments":
			err = json.Unmarshal(v, &args)
		case "WorkingDirectory":
			err = json.Unmarshal(v, &dir)
		case "StartInterval":
			err = json.Unmarshal(v, &interval)
		case "StartCalendarInterval":
			if json.Unmarshal(v, &calendar) != nil {
				calendar = make([]calendarSlot, 1)
				err = json.Unmarshal(v, &calendar[0])
			}
		case "RunAtLoad":
			err = json.Unmarshal(v, &runAtLoad)
		case "StandardOutPath", "StandardErrorPath":
			c.Notes = append(c.Notes, k+" is not kept: output goes to the job's forgectl log")
		case "ProcessType", "Nice", "LowPriorityIO", "LowPriorityBackgroundIO":
			c.Notes = append(c.Notes, k+" is not kept")
		case "EnvironmentVariables":
			var env map[string]string
			if err = json.Unmarshal(v, &env); err == nil {
				onlyAmbient := true
				for ek := range env {
					if ek != "PATH" && ek != "HOME" {
						onlyAmbient = false
						break
					}
				}
				if !onlyAmbient {
					unknown = append(unknown, k)
				} else if len(env) > 0 {
					c.Notes = append(c.Notes, "EnvironmentVariables (PATH/HOME) is not kept: jobs run with the schedule agent's PATH and HOME")
				}
			}
		default:
			unknown = append(unknown, k)
		}
		if err != nil {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(c.Notes)
	if runAtLoad {
		c.Notes = append(c.Notes, "RunAtLoad is not kept: it will no longer run at login")
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		c.Refusal = "a job has no equivalent for " + strings.Join(unknown, ", ")
		return
	}
	if label != c.ID {
		c.Refusal = "its Label does not match its file name"
		return
	}
	if len(args) == 0 && program != "" {
		args = []string{program}
	} else if program != "" {
		args[0] = program
	}
	c.Job.Name = jobName(label[strings.LastIndex(label, ".")+1:])
	c.Job.Command = args
	if c.Job.Dir = dir; dir == "" {
		c.Job.Dir = "/" // where launchd starts a job that names no directory
	}
	switch {
	case interval > 0 && len(calendar) > 0:
		c.Refusal = "it has both StartInterval and StartCalendarInterval"
	case interval > 0:
		c.Job.Every = everyText(interval)
	case len(calendar) > 0:
		c.Job.At, c.Job.Every, c.Refusal = calendarWhen(calendar)
	default:
		c.Refusal = "it has no schedule"
	}
	c.check()
}

// everyText words an interval in its largest whole unit.
func everyText(seconds int) string {
	for _, u := range []struct {
		n    int
		unit string
	}{{86400, "d"}, {3600, "h"}, {60, "m"}} {
		if seconds%u.n == 0 {
			return strconv.Itoa(seconds/u.n) + u.unit
		}
	}
	return strconv.Itoa(seconds) + "s"
}

// calendarWhen turns calendar slots into at (one time, on some weekdays) or
// every = "1h" (a minute alone).
func calendarWhen(slots []calendarSlot) (at, every, refusal string) {
	const no = "its StartCalendarInterval is not one time on some weekdays"
	first := slots[0]
	if len(slots) == 1 && first.Minute != nil && first.Hour == nil && first.Day == nil && first.Weekday == nil && first.Month == nil {
		return "", "1h", ""
	}
	var days []int
	for _, s := range slots {
		if s.Minute == nil || s.Hour == nil || s.Day != nil || s.Month != nil || *s.Minute != *first.Minute || *s.Hour != *first.Hour {
			return "", "", no
		}
		if s.Weekday == nil {
			if len(slots) > 1 {
				return "", "", no
			}
			continue
		}
		days = append(days, *s.Weekday)
	}
	at, ok := atSpec(*first.Hour, *first.Minute, days)
	if !ok {
		return "", "", no
	}
	return at, "", ""
}

// atSpec words an at value. Days count from Sunday as 0; 7 is Sunday too.
func atSpec(hour, minute int, days []int) (string, bool) {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return "", false
	}
	clock := fmt.Sprintf("%02d:%02d", hour, minute)
	if len(days) == 0 {
		return clock, true
	}
	var set [7]bool
	for _, d := range days {
		if d < 0 || d > 7 {
			return "", false
		}
		set[d%7] = true
	}
	var names []string
	for d, on := range set {
		if on {
			names = append(names, strings.ToLower(time.Weekday(d).String()[:3]))
		}
	}
	return strings.Join(names, ",") + " " + clock, true
}

// check runs the job through config's own validation.
func (c *Candidate) check() {
	if c.Refusal != "" {
		return
	}
	// The original had no limit, so the longest one, and it says so.
	c.Job.TimeoutSeconds = config.ScheduleMaxTimeoutSeconds
	c.Notes = append(c.Notes, "a run is ended after 24 hours (timeout_seconds), and programs are looked up on the agent's PATH",
		"a process the command leaves in the background is ended when the command exits, and the run can still count as ok")
	if c.Job.Every != "" {
		c.Notes = append(c.Notes, "it runs every "+c.Job.Every+" counted from its last start, not at the clock times it has now")
	}
	if err := (config.ScheduleConfig{Jobs: []config.ScheduleJob{c.Job}}).Validate(nil); err != nil {
		_, reason, _ := strings.Cut(err.Error(), "): ")
		if reason == "" {
			reason = err.Error()
		}
		c.Refusal = reason
	}
}

var nameJunk = lazyregexp.New(`[^a-z0-9]+`)

// jobName makes a job name out of a label or a program name.
func jobName(s string) string {
	s = strings.Trim(nameJunk.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		return "job"
	}
	return s
}

func (im Importer) crontab(ctx context.Context) (string, error) {
	out, err := im.Agent.Runner.Run(ctx, "crontab", "-l")
	if err == nil {
		return out, nil
	}
	var ce *exec.CommandError
	if errors.Is(err, osexec.ErrNotFound) || errors.As(err, &ce) && strings.Contains(ce.Stderr, "no crontab for") {
		return "", nil
	}
	return "", errors.New("`crontab -l` failed")
}

var (
	cronEnvRe  = lazyregexp.New(`^\s*("[^"]*"|'[^']*'|[A-Za-z_][A-Za-z0-9_]*)\s*=`)
	cronLineRe = lazyregexp.New(`^\s*(@\S+|\S+\s+\S+\s+\S+\s+\S+\s+\S+)\s+(\S.*)$`)
	programRe  = lazyregexp.New(`^[A-Za-z0-9_./~-]+`)
)

func parseCrontab(text string) []Candidate {
	var out []Candidate
	env := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if cronEnvRe.MatchString(line) {
			env = true
			continue
		}
		c := Candidate{ID: fmt.Sprintf("cron:%x", sha256.Sum256([]byte(line)))[:len("cron:")+10], Source: "crontab"}
		m := cronLineRe.FindStringSubmatch(line)
		switch {
		case m == nil:
			c.Refusal = "the line does not read as a cron entry"
		case env:
			// Every setting above a line applies to it.
			c.Refusal = "the crontab sets environment variables, which a job cannot"
		case strings.Contains(m[2], "%"):
			c.Refusal = "its command holds a %, which cron treats specially"
		default:
			c.Job.Command = []string{"/bin/sh", "-c", strings.TrimRight(m[2], " \t")}
			c.Job.Name = jobName(filepath.Base(programRe.FindString(m[2])))
			c.Job.At, c.Job.Every, c.Refusal = cronWhen(strings.Fields(m[1]))
			c.check()
		}
		out = append(out, c)
	}
	return out
}

// cronWhen reads the cron schedules a job can express.
func cronWhen(f []string) (at, every, refusal string) {
	const no = "its cron schedule has no equivalent (use one time on some weekdays, or a plain interval)"
	if len(f) == 1 {
		switch f[0] {
		case "@hourly":
			return "", "1h", ""
		case "@daily", "@midnight":
			return "00:00", "", ""
		case "@weekly":
			return "sun 00:00", "", ""
		}
		return "", "", no
	}
	minute, hour, dow := f[0], f[1], f[4]
	if f[2] != "*" || f[3] != "*" {
		return "", "", no
	}
	m, merr := strconv.Atoi(minute)
	h, herr := strconv.Atoi(hour)
	if merr == nil && herr == nil {
		days, ok := cronDays(dow)
		if ok {
			if at, ok := atSpec(h, m, days); ok {
				return at, "", ""
			}
		}
		return "", "", no
	}
	if dow != "*" {
		return "", "", no
	}
	if n, ok := cronStep(minute, 60); ok && hour == "*" {
		return "", fmt.Sprintf("%dm", n), ""
	}
	if merr != nil || m < 0 || m > 59 {
		return "", "", no
	}
	if hour == "*" {
		return "", "1h", ""
	}
	if n, ok := cronStep(hour, 24); ok && n == 24 {
		return fmt.Sprintf("00:%02d", m), "", ""
	} else if ok {
		return "", fmt.Sprintf("%dh", n), ""
	}
	return "", "", no
}

// cronStep reads */N where N divides the field, so the steps are even.
func cronStep(s string, field int) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "*/"))
	return n, strings.HasPrefix(s, "*/") && err == nil && n > 0 && field%n == 0
}

// cronDays reads a day-of-week field: *, or numbers, names and ranges.
func cronDays(s string) ([]int, bool) {
	if s == "*" {
		return nil, true
	}
	day := func(s string) int {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 7 {
			return n
		}
		for d := range 7 {
			if strings.EqualFold(s, time.Weekday(d).String()[:3]) {
				return d
			}
		}
		return -1
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		from, to := day(lo), day(lo)
		if isRange {
			to = day(hi)
		}
		if from < 0 || to < from {
			return nil, false
		}
		for d := from; d <= to; d++ {
			out = append(out, d)
		}
	}
	return out, true
}

// TOML renders job as the block to add to config.toml.
func TOML(job config.ScheduleJob) string {
	var b strings.Builder
	b.WriteString("[[schedule.job]]\nname = " + tomlString(job.Name) + "\ncommand = [")
	for i, arg := range job.Command {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(tomlString(arg))
	}
	b.WriteString("]\n")
	for _, kv := range [][2]string{{"every", job.Every}, {"at", job.At}, {"dir", job.Dir}} {
		if kv[1] != "" {
			b.WriteString(kv[0] + " = " + tomlString(kv[1]) + "\n")
		}
	}
	if len(job.Env) > 0 {
		b.WriteString("env = { ")
		for i, k := range slices.Sorted(maps.Keys(job.Env)) {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(k + " = " + tomlString(job.Env[k]))
		}
		b.WriteString(" }\n")
	}
	if job.TimeoutSeconds != 0 {
		fmt.Fprintf(&b, "timeout_seconds = %d\n", job.TimeoutSeconds)
	}
	return b.String()
}

// tomlString quotes s, which validation has shown to be UTF-8 with no control
// characters.
func tomlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
