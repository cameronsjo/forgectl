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
	now time.Time
	out *bytes.Buffer
}

func newFixture(t *testing.T, jobs ...config.ScheduleJob) *fixture {
	t.Helper()
	f := &fixture{now: time.Now(), out: &bytes.Buffer{}}
	if err := (config.ScheduleConfig{Jobs: jobs}).Validate(nil); err != nil {
		t.Fatal(err)
	}
	f.Runner = Runner{Store: Store{Dir: filepath.Join(t.TempDir(), "schedule")}, Jobs: jobs, Home: t.TempDir(), Now: func() time.Time { return f.now }, Out: f.out}
	return f
}

func (f *fixture) tickAfter(t *testing.T, d time.Duration) JobState {
	t.Helper()
	f.now = f.now.Add(d)
	if err := f.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.state(t, f.Jobs[0].Name)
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
	if home, _ := filepath.EvalSymlinks(f.Home); !strings.Contains(f.log(t, "good"), home) {
		t.Errorf("good did not run in the home directory: %q", f.log(t, "good"))
	}
	if st := f.state(t, "absent"); st.Outcome != OutcomeFailed || st.Exit != -1 {
		t.Errorf("absent: %+v", st)
	}
	if fi, err := os.Stat(f.Store.LogPath("bad")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode: %v %v", fi, err)
	}
}

func TestDestructiveRunsDryUntilEnabled(t *testing.T) {
	job := config.ScheduleJob{Name: "a", Command: []string{"/bin/echo", "args:"}, Every: "24h", Destructive: true, DryRunFlag: "--dry-run"}
	f := newFixture(t, job)
	f.tickAfter(t, 0)
	if st := f.tickAfter(t, 24*time.Hour); !st.DryRun || !strings.Contains(f.log(t, "a"), "args: --dry-run") {
		t.Errorf("%+v\n%s", st, f.log(t, "a"))
	}
	f.Jobs[0].Enabled = true
	if st := f.tickAfter(t, 24*time.Hour); st.DryRun || !strings.HasSuffix(strings.TrimSpace(strings.Split(f.log(t, "a"), "live)\n")[1]), "ok, exit 0") {
		t.Errorf("%+v\n%s", st, f.log(t, "a"))
	}
}

// A run whose process died must not be started again before its next slot.
func TestTick_InterruptedRunWaitsForItsSlot(t *testing.T) {
	f := newFixture(t, shJob("a", "printf x >> ran"))
	f.tickAfter(t, 0)
	if err := f.Store.save(map[string]JobState{"a": {FirstSeen: f.now, LastStart: f.now, Outcome: OutcomeRunning, Exit: -1}, "gone": {}}); err != nil {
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
		st, err := f.RunNow(ctx, job, false, nil)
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
