// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
	"github.com/cameronsjo/forgectl/internal/redact"
)

// overdueAfter is how far past its slot a job may be before it counts as
// overdue: three looks of the agent.
const overdueAfter = 3 * config.ScheduleTick

// JobStatus is one job as `schedule list` and the doctor see it.
type JobStatus struct {
	Job   config.ScheduleJob
	State JobState
	// Seen is false until a tick has recorded the job with its present
	// schedule; Next is then zero.
	Seen    bool
	Next    time.Time
	Overdue bool
}

// Statuses joins the declared jobs with their recorded state.
func Statuses(jobs []config.ScheduleJob, states map[string]JobState, now time.Time) ([]JobStatus, error) {
	out := make([]JobStatus, 0, len(jobs))
	busy := false
	for _, job := range jobs {
		when, err := job.When()
		if err != nil {
			return nil, err
		}
		st := states[job.Name]
		js := JobStatus{Job: job, State: st, Seen: st.Schedule == When(job)}
		if js.Seen {
			js.Next = when.Next(st.base().Local())
		}
		if st.Outcome == OutcomeRunning {
			if now.Before(st.LastStart.Add(job.Timeout() + 3*stopGrace)) {
				busy = true
			} else {
				// Its process died and no tick has run since to say so.
				js.State.Outcome = OutcomeInterrupted
			}
		}
		out = append(out, js)
	}
	for i := range out {
		// Jobs run one at a time, so one waiting behind another is not late.
		out[i].Overdue = !busy && out[i].Seen && now.After(out[i].Next.Add(overdueAfter))
	}
	return out, nil
}

// Failed reports whether the job's last run ended badly.
func (s JobStatus) Failed() bool {
	switch s.State.Outcome {
	case OutcomeFailed, OutcomeTimeout, OutcomeInterrupted:
		return true
	}
	return false
}

// ShownArgv is argv as it may be printed: whole, except that an element that
// looks like a credential, alone or after the flag before it, is withheld.
func ShownArgv(argv []string) []string {
	out := make([]string, len(argv))
	prev, line := "", ""
	for i, arg := range argv {
		out[i] = arg
		before := line
		line += " " + arg
		if withheld(arg) || !withheld(prev) && withheld(prev+" "+arg) || webhookRe.MatchString(arg) ||
			slices.ContainsFunc(toolPasswordRes, func(re *lazyregexp.Regexp) bool {
				return re.MatchString(line) && !re.MatchString(before)
			}) {
			out[i] = redact.ArgMarker
		}
		prev = arg
	}
	return out
}

// toolPasswordRes find the password spellings redact cannot judge without
// knowing the program. Each is matched on its own, so one tool's password does
// not hide that another's follows it.
var toolPasswordRes = []*lazyregexp.Regexp{
	lazyregexp.New(`\bcurl\b.*\s(-\w*u|--user)[ =]?\S+:\S`),
	lazyregexp.New(`\b(mysql|mariadb)\S*\s(.*\s)?-p\S`),
	// Only sshpass's own options may come before its -p: ssh's -p is a port.
	lazyregexp.New(`\bsshpass\s+(-v+\s+|-P.*\s)*-v*p\s*\S`),
	lazyregexp.New(`\bredis-cli\s(.*\s)?-a\s+\S`),
}

// webhookRe finds a Slack or Discord webhook URL, whose path is the credential.
var webhookRe = lazyregexp.New(`(?i)\b(hooks\.slack(-gov)?\.com/\w+/|discord(app)?\.com/api/(v\d+/)?webhooks/)\w`)

func withheld(s string) bool { return redact.Stdout(s) != s }

// Verdict is the doctor's view of the schedule.
type Verdict struct {
	Failed, Warn bool
	Detail, Hint string
}

// Settled reports whether config.toml and the agent's file, if this system
// has one, have stood unchanged for several ticks, so that a tick should have
// seen every job.
func Settled(now time.Time, configPath string, agent AgentStatus) bool {
	paths := []string{configPath}
	if agent.Supported() {
		paths = append(paths, agent.Path)
	}
	for _, path := range paths {
		fi, err := os.Stat(path)
		if err != nil || !now.After(fi.ModTime().Add(overdueAfter)) {
			return false
		}
	}
	return true
}

// Judge decides the doctor's row. A failed run outranks a missing agent.
// settled is Settled's answer: until then, a job no tick has seen is new.
func Judge(jobs []JobStatus, agent AgentStatus, settled bool) Verdict {
	var failed, overdue, unseen []string
	busy := false
	hint := ""
	for _, j := range jobs {
		if j.Failed() {
			failed = append(failed, Describe(j.Job.Name, j.State))
			if hint == "" {
				hint = "see `forgectl schedule log " + j.Job.Name + "`, then `forgectl schedule run " + j.Job.Name + "` to clear it"
			}
		}
		if j.Overdue {
			overdue = append(overdue, j.Job.Name)
		}
		if !j.Seen {
			unseen = append(unseen, j.Job.Name)
		}
		busy = busy || j.State.Outcome == OutcomeRunning
	}
	ok := fmt.Sprintf("%d job(s), agent loaded", len(jobs))
	seer, stuck := "the agent", "the agent is loaded but has not run or recorded them; run `forgectl schedule tick` and read its error"
	if !agent.Supported() {
		// `schedule install` refuses here, so the user's own scheduler ticks.
		ok = fmt.Sprintf("%d job(s); your own scheduler must run `forgectl schedule tick`, as no agent can be installed on this system", len(jobs))
		seer, stuck = "a tick", "run `forgectl schedule tick` every few minutes from your own scheduler; if it already does, run it by hand and read its error"
	}
	switch {
	case len(failed) > 0:
		return Verdict{Failed: true, Detail: "last run failed: " + strings.Join(failed, ", "), Hint: hint}
	case agent.Supported() && !agent.Working():
		return Verdict{Warn: true, Detail: fmt.Sprintf("%d job(s) declared, but no agent runs them", len(jobs)), Hint: "run `forgectl schedule install`"}
	case len(overdue) > 0:
		return Verdict{Warn: true, Detail: "overdue: " + strings.Join(overdue, ", "), Hint: stuck}
	case settled && !busy && len(unseen) > 0:
		return Verdict{Warn: true, Detail: "never seen by " + seer + ": " + strings.Join(unseen, ", "), Hint: stuck}
	}
	return Verdict{Detail: ok}
}
