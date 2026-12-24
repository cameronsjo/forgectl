// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package schedule runs the recurring jobs declared in config.toml
// (forgectl#1542). One agent per machine calls Runner.Tick every few minutes;
// everything else is derived from the jobs and one state file:
//
//	<config dir>/schedule/state.json        when each job was first seen and last run
//	<config dir>/schedule/state.json.lock   held for a whole tick or manual run
//	<config dir>/schedule/logs/<name>.log   a job's output
//	<config dir>/schedule/imported/         what `schedule import` removed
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
	// FirstSeen is when a tick first saw the job: its first slot is counted
	// from here.
	FirstSeen time.Time `json:"first_seen"`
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
	Jobs  []config.ScheduleJob
	// Home is the default working directory and what a leading ~/ expands to.
	Home string
	Now  func() time.Time
	// Out gets one line per run, and a manual run's output.
	Out io.Writer
}

// Tick runs every due job, one after another in config order. A failed job is
// recorded, not returned: the error is for a tick that could not do its work.
func (r Runner) Tick(ctx context.Context) error {
	return r.Store.lock(nil, func() error {
		states, err := r.Store.Load()
		if err != nil {
			return err
		}
		if r.reconcile(states) {
			if err := r.Store.save(states); err != nil {
				return err
			}
		}
		for _, job := range r.Jobs {
			when, err := job.When()
			if err != nil {
				return err
			}
			// In local time: an at slot is a wall-clock time.
			if !when.Due(states[job.Name].base().Local(), r.Now()) {
				continue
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

// RunNow runs one job whatever its schedule says.
func (r Runner) RunNow(ctx context.Context, job config.ScheduleJob, dryRun bool, onWait func()) (JobState, error) {
	var st JobState
	err := r.Store.lock(onWait, func() error {
		if ctx.Err() != nil {
			return ctx.Err() // stopped while waiting for the lock
		}
		states, err := r.Store.Load()
		if err != nil {
			return err
		}
		r.reconcile(states)
		st, err = r.run(ctx, states, job, dryRun, "manual", r.Out)
		return err
	})
	return st, err
}

// reconcile brings states in line with the declared jobs, and reports a
// change. The caller holds the lock, so a run still marked running belongs to
// a process that died.
func (r Runner) reconcile(states map[string]JobState) (changed bool) {
	declared := map[string]bool{}
	for _, job := range r.Jobs {
		declared[job.Name] = true
		st, ok := states[job.Name]
		if !ok {
			states[job.Name] = JobState{FirstSeen: r.Now().UTC()}
			changed = true
		} else if st.Outcome == OutcomeRunning {
			st.Outcome, st.Exit = OutcomeInterrupted, -1
			states[job.Name] = st
			changed = true
		}
	}
	for name := range states {
		if !declared[name] {
			delete(states, name)
			changed = true
		}
	}
	return changed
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
