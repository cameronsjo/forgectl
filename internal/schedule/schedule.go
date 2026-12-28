// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package schedule runs the recurring jobs declared in config.toml
// (forgectl#1542). One agent per machine calls Runner.Tick every few minutes;
// everything else is derived from the jobs and one state file:
//
//	<config dir>/schedule/state.json        when each job was first seen and last run
//	<config dir>/schedule/state.json.lock   held for a whole tick or manual run
//	<config dir>/schedule/logs/<name>.log   a job's output
package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Outcome is how a run ended.
type Outcome string

const (
	// OutcomeRunning is recorded before the command starts.
	OutcomeRunning     Outcome = "running"
	OutcomeOK          Outcome = "ok"
	OutcomeFailed      Outcome = "failed"
	OutcomeTimeout     Outcome = "timeout"
	OutcomeInterrupted Outcome = "interrupted"
)

// JobState is what forgectl remembers about one job.
type JobState struct {
	// FirstSeen is when forgectl first saw the job with this Schedule: its
	// first slot is counted from here.
	FirstSeen time.Time `json:"first_seen"`
	Schedule  string    `json:"schedule"`
	LastStart time.Time `json:"last_start,omitzero"`
	LastEnd   time.Time `json:"last_end,omitzero"`
	Outcome   Outcome   `json:"outcome,omitempty"`
	// Exit is the exit code, or -1 when the command did not exit by itself.
	Exit    int    `json:"exit"`
	DryRun  bool   `json:"dry_run,omitempty"`
	Trigger string `json:"trigger,omitempty"`
}

// base is the time the job's next slot is counted from.
func (s JobState) base() time.Time {
	if s.LastStart.After(s.FirstSeen) {
		return s.LastStart
	}
	return s.FirstSeen
}

// Store is the schedule directory.
type Store struct{ Dir string }

func (s Store) statePath() string { return filepath.Join(s.Dir, "state.json") }

// LogPath is the named job's log. name must have passed ValidScheduleName.
func (s Store) LogPath(name string) string { return filepath.Join(s.Dir, "logs", name+".log") }

// AgentLogPath receives what the agent itself prints.
func (s Store) AgentLogPath() string { return filepath.Join(s.Dir, "agent.log") }

// Load reads the state. No file is an empty state.
func (s Store) Load() (map[string]JobState, error) {
	states := map[string]JobState{}
	data, err := os.ReadFile(s.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return states, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the schedule state: %w", termsafe.Error(err))
	}
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, fmt.Errorf("%s is not valid; delete it to start the schedule's records over: %w", termsafe.QuotePath(s.statePath()), termsafe.Error(err))
	}
	if states == nil { // the file held null
		states = map[string]JobState{}
	}
	return states, nil
}

func (s Store) save(states map[string]JobState) error {
	var data bytes.Buffer
	enc := termsafe.JSONEncoder(&data)
	enc.SetIndent("", "  ")
	if err := enc.Encode(states); err != nil {
		return err
	}
	return WriteFile(s.statePath(), data.Bytes(), 0o600)
}

// WriteFile replaces path through a synced temp file and a rename, so a crash
// leaves the old file or the new one.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return termsafe.Error(err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return termsafe.Error(err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone after the rename
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(perm), tmp.Sync(), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return termsafe.Error(err)
}

// lock runs fn holding the schedule's one lock, so runs never overlap.
func (s Store) lock(onWait func(), fn func() error) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return termsafe.Error(err)
	}
	return config.WithFileLockNotify(s.statePath(), onWait, fn)
}

// Runner runs jobs.
type Runner struct {
	Store Store
	// Jobs reads the declared jobs. It is called again before each run: the
	// lock and the jobs ahead can take hours, and a job switched back to dry
	// runs or removed meanwhile must not run live.
	Jobs func() ([]config.ScheduleJob, error)
	// Guard, when set, wraps the context once the lock is held, so a signal
	// ends a run cleanly but a wait for the lock at once.
	Guard func(context.Context) (context.Context, context.CancelFunc)
	// Home is the default working directory and what a leading ~/ expands to.
	Home string
	Now  func() time.Time
	// Out gets one line per run, and a manual run's output as echoWriter
	// shows it.
	Out io.Writer
}

// Tick runs every due job, one after another in config order. A failed job is
// recorded, not returned: the error is for a tick that could not do its work.
func (r Runner) Tick(ctx context.Context) error {
	return r.Store.lock(nil, func() error {
		ctx, stop := r.guard(ctx)
		defer stop()
		jobs, states, changed, err := r.load()
		if err != nil {
			return err
		}
		if changed {
			if err := r.Store.save(states); err != nil {
				return err
			}
		}
		for _, first := range jobs {
			when, err := first.When()
			if err != nil {
				return err
			}
			// In local time: an at slot is a wall-clock time.
			if !when.Due(states[first.Name].base().Local(), r.Now()) {
				continue
			}
			now, err := r.Jobs()
			if err != nil {
				return err
			}
			job, ok := find(now, first.Name)
			if !ok || When(job) != states[job.Name].Schedule {
				continue // removed or rescheduled since; the next tick sees to it
			}
			if ctx.Err() != nil {
				return nil // told to stop; the rest stay due
			}
			if _, err := r.run(ctx, states, job, job.DryRun(), "schedule", nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// ErrNoDryRun reports a dry run asked of a job that has no dry_run.
var ErrNoDryRun = errors.New("it has no dry_run command, so it cannot make a dry run")

// ErrNoJob reports a name no declared job has.
var ErrNoJob = errors.New("no job has this name; `forgectl schedule list` shows them")

// RunNow runs the named job whatever its schedule says. A dry run of a job
// that is live is not recorded: it must not stand in for the real run, in the
// schedule or as the last outcome.
func (r Runner) RunNow(ctx context.Context, name string, dryRun bool, onWait func()) (JobState, error) {
	var st JobState
	err := r.Store.lock(onWait, func() error {
		ctx, stop := r.guard(ctx)
		defer stop()
		jobs, states, _, err := r.load()
		if err != nil {
			return err
		}
		job, ok := find(jobs, name)
		switch {
		case !ok:
			return ErrNoJob
		case dryRun && len(job.DryRunCommand) == 0:
			return ErrNoDryRun
		case dryRun && !job.DryRun():
			st = JobState{DryRun: true}
			st.Outcome, st.Exit = r.execute(ctx, job, true, "manual", r.Out)
			return nil
		}
		st, err = r.run(ctx, states, job, job.DryRun(), "manual", r.Out)
		return err
	})
	return st, err
}

func (r Runner) guard(ctx context.Context) (context.Context, context.CancelFunc) {
	if r.Guard == nil {
		return ctx, func() {}
	}
	return r.Guard(ctx)
}

// load reads the jobs and their state, brought in line, and reports whether
// reconcile changed states. The caller holds the lock.
func (r Runner) load() ([]config.ScheduleJob, map[string]JobState, bool, error) {
	jobs, err := r.Jobs()
	if err != nil {
		return nil, nil, false, err
	}
	states, err := r.Store.Load()
	if err != nil {
		return nil, nil, false, err
	}
	changed := r.reconcile(jobs, states)
	return jobs, states, changed, nil
}

func find(jobs []config.ScheduleJob, name string) (config.ScheduleJob, bool) {
	for _, j := range jobs {
		if j.Name == name {
			return j, true
		}
	}
	return config.ScheduleJob{}, false
}

// When words a job's schedule.
func When(job config.ScheduleJob) string {
	if job.Every != "" {
		return "every " + job.Every
	}
	return "at " + job.At
}

// reconcile brings states in line with the declared jobs and reports whether
// any entry was added, updated, or removed. The caller holds the lock, so a
// run still marked running belongs to a process that died.
func (r Runner) reconcile(jobs []config.ScheduleJob, states map[string]JobState) bool {
	changed := false
	for _, job := range jobs {
		st, existed := states[job.Name]
		prev := st
		// A new schedule counts from now, as a new job does: its earlier
		// slots were never promised, so none of them was missed.
		if when := When(job); st.Schedule != when {
			st.Schedule, st.FirstSeen = when, r.Now().UTC()
		}
		// A time still to come was recorded while the clock was ahead. Kept,
		// it would hold the job back until then.
		for _, at := range []*time.Time{&st.FirstSeen, &st.LastStart, &st.LastEnd} {
			if now := r.Now().UTC(); at.After(now) {
				*at = now
			}
		}
		if st.Outcome == OutcomeRunning {
			st.Outcome, st.Exit = OutcomeInterrupted, -1
		}
		if !existed || !sameJobState(prev, st) {
			changed = true
		}
		states[job.Name] = st
	}
	for name := range states {
		if _, ok := find(jobs, name); !ok {
			delete(states, name)
			changed = true
		}
	}
	return changed
}

func sameJobState(a, b JobState) bool {
	return a.FirstSeen.Equal(b.FirstSeen) &&
		a.Schedule == b.Schedule &&
		a.LastStart.Equal(b.LastStart) &&
		a.LastEnd.Equal(b.LastEnd) &&
		a.Outcome == b.Outcome &&
		a.Exit == b.Exit &&
		a.DryRun == b.DryRun &&
		a.Trigger == b.Trigger
}

// run runs one job and records it. The start is saved first: if this process
// dies, the job waits for its next slot instead of starting on every tick.
func (r Runner) run(ctx context.Context, states map[string]JobState, job config.ScheduleJob, dryRun bool, trigger string, echo io.Writer) (JobState, error) {
	st := states[job.Name]
	st.LastStart, st.LastEnd = r.Now().UTC(), time.Time{}
	st.Outcome, st.Exit, st.DryRun, st.Trigger = OutcomeRunning, -1, dryRun, trigger
	states[job.Name] = st
	if err := r.Store.save(states); err != nil {
		return st, fmt.Errorf("record the start of %s: %w", job.Name, err)
	}

	st.Outcome, st.Exit = r.execute(ctx, job, dryRun, trigger, echo)
	st.LastEnd = r.Now().UTC()
	states[job.Name] = st
	fmt.Fprintf(r.Out, "%s %s\n", st.LastEnd.Format(time.RFC3339), Describe(job.Name, st)) //nolint:errcheck // the state file is the record
	if err := r.Store.save(states); err != nil {
		return st, fmt.Errorf("record the end of %s: %w", job.Name, err)
	}
	return st, nil
}

// Describe is one line on a finished run.
func Describe(name string, st JobState) string {
	s := name + ": " + string(st.Outcome)
	if st.Outcome == OutcomeFailed && st.Exit >= 0 {
		s += fmt.Sprintf(" (exit %d)", st.Exit)
	}
	if st.DryRun {
		s += " (dry run)"
	}
	return s
}

// expandHome replaces a leading ~/ (or a bare ~).
func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}
