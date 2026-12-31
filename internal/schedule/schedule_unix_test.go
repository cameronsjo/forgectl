// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package schedule

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
)

type fixture struct {
	Runner
	jobs []config.ScheduleJob
	now  time.Time
	out  *bytes.Buffer
}

func newFixture(t *testing.T, jobs ...config.ScheduleJob) *fixture {
	t.Helper()
	f := &fixture{jobs: jobs, now: time.Now(), out: &bytes.Buffer{}}
	if err := (config.ScheduleConfig{Jobs: jobs}).Validate(nil); err != nil {
		t.Fatal(err)
	}
	f.Runner = Runner{Store: Store{Dir: filepath.Join(t.TempDir(), "schedule")}, Jobs: func() ([]config.ScheduleJob, error) { return f.jobs, nil }, Home: t.TempDir(), Now: func() time.Time { return f.now }, Out: f.out}
	return f
}

func (f *fixture) tickAfter(t *testing.T, d time.Duration) JobState {
	t.Helper()
	f.now = f.now.Add(d)
	if err := f.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.state(t, f.jobs[0].Name)
}

func (f *fixture) state(t *testing.T, name string) JobState {
	t.Helper()
	states, err := f.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return states[name]
}

func (f *fixture) log(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(f.Store.LogPath(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// count is how often a job that appends to ~/ran ran.
func (f *fixture) count(t *testing.T) int {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(f.Home, "ran"))
	return strings.Count(string(data), "x")
}

func shJob(name, script string) config.ScheduleJob {
	return config.ScheduleJob{Name: name, Command: []string{"/bin/sh", "-c", script}, Every: "24h"}
}

func TestTick_FirstSlotThenOncePerSleep(t *testing.T) {
	f := newFixture(t, shJob("a", "printf x >> ran"))
	f.tickAfter(t, 0)
	f.tickAfter(t, time.Hour)
	if n := f.count(t); n != 0 {
		t.Fatalf("a newly seen job ran %d times before its first slot", n)
	}
	f.tickAfter(t, 24*time.Hour)
	f.tickAfter(t, 5*time.Minute)
	if n := f.count(t); n != 1 {
		t.Fatalf("ran %d times at its first slot, want 1", n)
	}
	f.tickAfter(t, 3*24*time.Hour) // asleep through three slots
	f.tickAfter(t, 5*time.Minute)
	if n := f.count(t); n != 2 {
		t.Fatalf("ran %d times after a long sleep, want 2 in all", n)
	}
}

func TestTick_RecordsFailureAndGoesOn(t *testing.T) {
	f := newFixture(t, shJob("bad", "echo oops >&2; exit 3"), shJob("good", "pwd"), config.ScheduleJob{Name: "absent", Command: []string{"/no/such/program"}, Every: "24h"})
	f.tickAfter(t, 0)
	st := f.tickAfter(t, 24*time.Hour)
	if st.Outcome != OutcomeFailed || st.Exit != 3 || st.Trigger != "schedule" || st.LastEnd.IsZero() {
		t.Errorf("bad: %+v", st)
	}
	if !strings.Contains(f.log(t, "bad"), "oops") {
		t.Errorf("log = %q", f.log(t, "bad"))
	}
	if st := f.state(t, "good"); st.Outcome != OutcomeOK || st.Exit != 0 {
		t.Errorf("good: %+v", st)
	}
	// pwd may print the directory unresolved, and macOS temp dirs are behind a symlink.
	ranIn, err := filepath.EvalSymlinks(strings.Split(f.log(t, "good"), "\n")[1])
	if home, homeErr := filepath.EvalSymlinks(f.Home); err != nil || homeErr != nil || ranIn != home {
		t.Errorf("good did not run in the home directory: %v %v %q", err, homeErr, f.log(t, "good"))
	}
	if st := f.state(t, "absent"); st.Outcome != OutcomeFailed || st.Exit != -1 {
		t.Errorf("absent: %+v", st)
	}
	if fi, err := os.Stat(f.Store.LogPath("bad")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode: %v %v", fi, err)
	}
}

func TestDestructiveRunsDryUntilEnabled(t *testing.T) {
	job := config.ScheduleJob{Name: "a", Command: []string{"/bin/echo", "live run"}, Every: "24h", Destructive: true, DryRunCommand: []string{"/bin/echo", "would delete"}}
	f := newFixture(t, job)
	f.tickAfter(t, 0)
	if st := f.tickAfter(t, 24*time.Hour); !st.DryRun || !strings.Contains(f.log(t, "a"), "\nwould delete\n") || strings.Contains(f.log(t, "a"), "live run") {
		t.Errorf("%+v\n%s", st, f.log(t, "a"))
	}
	f.jobs[0].Enabled = true
	if st := f.tickAfter(t, 24*time.Hour); st.DryRun || strings.Count(f.log(t, "a"), "\nlive run\n") != 1 || strings.Count(f.log(t, "a"), "would delete") != 1 {
		t.Errorf("%+v\n%s", st, f.log(t, "a"))
	}
}

// A run whose process died must not be started again before its next slot.
func TestTick_InterruptedRunWaitsForItsSlot(t *testing.T) {
	f := newFixture(t, shJob("a", "printf x >> ran"))
	f.tickAfter(t, 0)
	if err := f.Store.save(map[string]JobState{"a": {FirstSeen: f.now, Schedule: "every 24h", LastStart: f.now, Outcome: OutcomeRunning, Exit: -1}, "gone": {}}); err != nil {
		t.Fatal(err)
	}
	if st := f.tickAfter(t, 5*time.Minute); st.Outcome != OutcomeInterrupted || f.count(t) != 0 {
		t.Errorf("%+v, ran %d times", st, f.count(t))
	}
	if states, _ := f.Store.Load(); len(states) != 1 {
		t.Errorf("an undeclared job is still recorded: %v", states)
	}
}

// The end of a run takes the job's children with it.
func TestRun_TimeoutAndStopEndTheGroup(t *testing.T) {
	defer func(d time.Duration) { stopGrace = d }(stopGrace)
	stopGrace = 300 * time.Millisecond
	// The child ignores SIGTERM, so only the group's SIGKILL ends it.
	job := shJob("a", `(trap "" TERM; while :; do sleep 0.1; printf x >> ran; done) & wait`)
	job.TimeoutSeconds = 1
	f := newFixture(t, job)

	stopped := func(what string, want Outcome, ctx context.Context) {
		st, err := f.RunNow(ctx, "a", false, nil)
		if err != nil || st.Outcome != want || st.Exit != -1 {
			t.Errorf("%s: %+v, %v", what, st, err)
		}
		n := f.count(t)
		time.Sleep(400 * time.Millisecond)
		if f.count(t) != n {
			t.Errorf("%s: a child of the job is still running", what)
		}
	}
	stopped("timeout", OutcomeTimeout, t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	stopped("stop", OutcomeInterrupted, ctx)
}

func TestCappedWriter(t *testing.T) {
	var log, echo bytes.Buffer
	c := &cappedWriter{w: &log, echo: &echo, left: 4}
	for _, s := range []string{"abc", "def", "ghi"} {
		if n, err := c.Write([]byte(s)); n != 3 || err != nil {
			t.Fatal(n, err)
		}
	}
	if !strings.HasPrefix(log.String(), "abcd\nforgectl: output cut") || strings.Contains(log.String(), "ghi") || echo.String() != "abcdefghi" {
		t.Errorf("log %q, echo %q", log.String(), echo.String())
	}
}

func TestLoad_CorruptStateRunsNothing(t *testing.T) {
	f := newFixture(t, shJob("a", "printf x >> ran"))
	if err := WriteFile(f.Store.statePath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.Tick(t.Context()); err == nil || !strings.Contains(err.Error(), "state.json") {
		t.Errorf("err = %v", err)
	}
}

// Switching a job back to dry runs, or removing it, while a tick is on an
// earlier job must hold for that same tick.
func TestTick_RereadsConfigBeforeEachJob(t *testing.T) {
	del := config.ScheduleJob{Name: "del", Command: []string{"/bin/echo", "DELETING"}, Every: "24h", Destructive: true, DryRunCommand: []string{"/bin/echo", "would delete"}, Enabled: true}
	f := newFixture(t, shJob("first", "true"), del, shJob("removed", "printf x >> ran"))
	f.tickAfter(t, 0)
	calls := 0
	f.Jobs = func() ([]config.ScheduleJob, error) {
		calls++
		if calls > 2 { // the tick's own read, then the one before "first"
			del.Enabled = false
			return []config.ScheduleJob{f.jobs[0], del}, nil
		}
		return f.jobs, nil
	}
	f.tickAfter(t, 24*time.Hour)
	if log := f.log(t, "del"); !strings.Contains(log, "would delete") || strings.Contains(log, "DELETING") {
		t.Errorf("a job switched back to dry runs ran live:\n%s", log)
	}
	if f.count(t) != 0 {
		t.Error("a removed job ran")
	}
}

func TestTick_NewScheduleMissesNoSlot(t *testing.T) {
	f := newFixture(t, shJob("a", "printf x >> ran"))
	f.now = time.Date(2026, 12, 24, 3, 0, 0, 0, time.Local)
	f.jobs[0].Every, f.jobs[0].At = "", "04:00"
	f.tickAfter(t, 0)
	f.tickAfter(t, time.Hour)
	f.jobs[0].At = "05:00"
	f.tickAfter(t, 6*time.Hour) // 10:00: 05:00 has passed, but was not the schedule then
	if n := f.count(t); n != 1 {
		t.Errorf("ran %d times, want 1", n)
	}
	f.tickAfter(t, 19*time.Hour)
	if n := f.count(t); n != 2 {
		t.Errorf("ran %d times by the next day's slot, want 2", n)
	}
}

func TestTick_ClockWasAhead(t *testing.T) {
	const year = 365 * 24 * time.Hour
	f := newFixture(t, shJob("a", "printf x >> ran"))
	start := f.now
	f.tickAfter(t, year) // first seen while the clock is ahead
	f.now = start
	f.tickAfter(t, 0)
	f.tickAfter(t, 24*time.Hour)
	if n := f.count(t); n != 1 {
		t.Errorf("first seen ahead: ran %d times, want 1", n)
	}
	start = f.now
	f.tickAfter(t, year) // last run while the clock is ahead
	f.now = start
	st := f.tickAfter(t, 0)
	if n := f.count(t); n != 2 || st.LastStart.After(f.now) || st.LastEnd.After(f.now) {
		t.Errorf("clock put right: ran %d times, state %+v; want 2 and no time to come", n, st)
	}
	f.tickAfter(t, 24*time.Hour)
	if n := f.count(t); n != 3 {
		t.Errorf("last run ahead: ran %d times, want 3", n)
	}
}

func TestRunNow_DryRunOfLiveJobIsNotItsLastRun(t *testing.T) {
	f := newFixture(t, config.ScheduleJob{Name: "a", Command: []string{"/bin/echo", "go"}, Every: "24h", Destructive: true, Enabled: true, DryRunCommand: []string{"/bin/echo", "would go"}})
	f.tickAfter(t, 0)
	f.now = f.now.Add(23 * time.Hour)
	if st, err := f.RunNow(t.Context(), "a", true, nil); err != nil || st.Outcome != OutcomeOK || !st.DryRun {
		t.Fatalf("%+v, %v", st, err)
	}
	if st := f.state(t, "a"); !st.LastStart.IsZero() {
		t.Errorf("the dry run was recorded: %+v", st)
	}
	if st := f.tickAfter(t, time.Hour); st.Outcome != OutcomeOK || st.DryRun {
		t.Errorf("the real run did not happen at its slot: %+v", st)
	}
}

func TestRun_EndsWhatTheCommandLeft(t *testing.T) {
	// Output redirected, so nothing but the group shows the child is there.
	job := shJob("a", `(trap "sleep 0.3; echo clean > cleaned; exit" TERM; while :; do sleep 0.05; done) >/dev/null 2>&1 & sleep 0.2`)
	f := newFixture(t, job)
	if st, err := f.RunNow(t.Context(), "a", false, nil); err != nil || st.Outcome != OutcomeOK {
		t.Fatalf("%+v, %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(f.Home, "cleaned")); err != nil {
		t.Error("the child got no time to clean up")
	}
	if !strings.Contains(f.log(t, "a"), "left a process running") {
		t.Errorf("log = %q", f.log(t, "a"))
	}
}

// A line too long to hold must not be shown in parts, and nothing after it
// can be trusted either: it could have opened a key block.
func TestEchoWriter_LongLineEndsTheEcho(t *testing.T) {
	var out bytes.Buffer
	e := newEchoWriter(&out)
	part := bytes.Repeat([]byte("x"), maxEchoLine/2+1)
	for _, p := range [][]byte{[]byte("first\n"), part, part, []byte("\nlast\n")} {
		if n, err := e.Write(p); n != len(p) || err != nil {
			t.Fatal(n, err)
		}
	}
	e.flush()
	if got := out.String(); !strings.HasPrefix(got, "first\nforgectl: a line too long") || strings.Count(got, "\n") != 2 {
		t.Errorf("shows %.200q", got)
	}
}

// What the job printed last must not hide why forgectl ended it.
func TestRunNow_NoteSurvivesWithheldOutput(t *testing.T) {
	for _, script := range []string{"printf 'password=hunter2secret'", "echo '-----BEGIN PRIVATE KEY-----'", "head -c 1100000 /dev/zero | tr '\\0' x"} {
		job := shJob("a", script+"; sleep 5")
		job.TimeoutSeconds = 1
		f := newFixture(t, job)
		if st, err := f.RunNow(t.Context(), "a", false, nil); err != nil || st.Outcome != OutcomeTimeout {
			t.Fatalf("%+v, %v", st, err)
		}
		const note = "forgectl: stopped after 1s (timeout_seconds)\n"
		if got := f.out.String(); !strings.Contains(got, "\n"+note) || strings.Contains(got, "hunter2secret") {
			t.Errorf("%s: shows %.300q", script, got)
		}
		if !strings.Contains(f.log(t, "a"), note) {
			t.Errorf("%s: the log lacks the note", script)
		}
	}
}

func TestTick_IdleSkipsStateRewriteAndPerJobConfigReparse(t *testing.T) {
	f := newFixture(t, shJob("a", "true"), shJob("b", "true"), shJob("c", "true"))
	f.tickAfter(t, 0) // records initial FirstSeen in state.json

	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(f.Store.statePath(), old, old); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(f.Store.statePath())
	if err != nil {
		t.Fatal(err)
	}

	calls := 0
	f.Jobs = func() ([]config.ScheduleJob, error) {
		calls++
		return f.jobs, nil
	}
	f.tickAfter(t, 5*time.Minute) // none of the 24h jobs is due

	if calls != 1 {
		t.Errorf("idle tick called Jobs %d times, want 1", calls)
	}
	afterInfo, err := os.Stat(f.Store.statePath())
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) || !afterInfo.ModTime().Equal(old) {
		t.Errorf("idle tick rewrote state.json: mtime %v -> %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
}
