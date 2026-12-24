// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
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
		if withheld(arg) || !withheld(prev) && withheld(prev+" "+arg) ||
			toolPasswordRe.MatchString(line) && !toolPasswordRe.MatchString(before) {
			out[i] = redact.ArgMarker
		}
		prev = arg
	}
	return out
}

// toolPasswordRe finds the two password spellings redact cannot judge without
// knowing the program: curl's -u user:password and mysql's -ppassword.
var toolPasswordRe = regexp.MustCompile(`\bcurl\b.*\s(-\w*u|--user)[ =]?\S+:\S|\b(mysql|mariadb)\S*\s(.*\s)?-p\S`)

func withheld(s string) bool { return redact.Stdout(s) != s }

// Verdict is the doctor's view of the schedule.
type Verdict struct {
	Failed, Warn bool
	Detail, Hint string
}

// Judge decides the doctor's row. A failed run outranks a missing agent.
func Judge(jobs []JobStatus, agent AgentStatus) Verdict {
	var failed, overdue []string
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
	}
	switch {
	case len(failed) > 0:
		return Verdict{Failed: true, Detail: "last run failed: " + strings.Join(failed, ", "), Hint: hint}
	case !agent.Working():
		return Verdict{Warn: true, Detail: fmt.Sprintf("%d job(s) declared, but no agent runs them", len(jobs)), Hint: "run `forgectl schedule install`"}
	case len(overdue) > 0:
		return Verdict{Warn: true, Detail: "overdue: " + strings.Join(overdue, ", "), Hint: "the agent is loaded but has not run them; run `forgectl schedule tick` and read its error"}
	}
	return Verdict{Detail: fmt.Sprintf("%d job(s), agent loaded", len(jobs))}
}
