// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package config

import (
	"strings"
	"testing"
	"time"
)

func scheduleJobs(t *testing.T, body string) ([]ScheduleJob, error) {
	t.Helper()
	cfg, err := DecodeStrict([]byte("[[schedule.job]]\n" + body))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.ScheduleJobs()
}

func TestScheduleValidate(t *testing.T) {
	const ok = "name = \"a\"\ncommand = [\"x\"]\nevery = \"1h\"\n"
	for _, tc := range []struct{ name, body, want string }{
		{"minimal", ok, ""},
		{"unknown key", ok + "enabeld = true", "unknown key"},
		{"bad name", "name = \"../a\"\ncommand = [\"x\"]\nevery = \"1h\"", "name"},
		{"duplicate", ok + "[[schedule.job]]\n" + ok, "already has this name"},
		{"no command", "name = \"a\"\nevery = \"1h\"", "command is empty"},
		{"relative program", "name = \"a\"\ncommand = [\"bin/x\"]\nevery = \"1h\"", "absolute"},
		{"control character", "name = \"a\"\ncommand = [\"x\", \"a\\nb\"]\nevery = \"1h\"", "control character"},
		{"both schedules", ok + "at = \"03:00\"", "exactly one"},
		{"no schedule", "name = \"a\"\ncommand = [\"x\"]", "exactly one"},
		{"relative dir", ok + "dir = \"x\"", "dir"},
		{"negative timeout", ok + "timeout_seconds = -1", "out of range"},
		{"enabled alone", ok + "enabled = true", "destructive = true"},
		{"dry_run alone", ok + "dry_run = [\"x\", \"-n\"]", "destructive = true"},
		{"destructive with no dry_run", ok + "destructive = true", "needs dry_run"},
		{"destructive, enabled, no dry_run", ok + "destructive = true\nenabled = true", ""},
		{"destructive with dry_run", ok + "destructive = true\ndry_run = [\"other\", \"--\", \"-n\"]", ""},
		{"dry_run is command", ok + "destructive = true\ndry_run = [\"x\"]", "same as command"},
		{"dry_run is command, enabled", ok + "destructive = true\nenabled = true\ndry_run = [\"x\"]", "same as command"},
		{"empty dry_run", ok + "destructive = true\ndry_run = []", "dry_run is empty"},
		{"withheld argument", "name = \"a\"\ncommand = [\"x\", \"--token\", \"[redacted-arg]\"]\nevery = \"1h\"", "command element 3 holds [redacted-arg]"},
		{"withheld inside an argument", "name = \"a\"\ncommand = [\"x\", \"--token=[redacted-arg]\"]\nevery = \"1h\"", "command element 2 holds [redacted-arg]"},
		{"withheld in dry_run", ok + "destructive = true\ndry_run = [\"x\", \"[redacted-arg]\"]", "dry_run element 2 holds [redacted-arg]"},
		{"withheld in an unused dry_run", ok + "destructive = true\nenabled = true\ndry_run = [\"x\", \"[redacted-arg]\"]", "dry_run element 2 holds [redacted-arg]"},
		{"relative dry_run program", ok + "destructive = true\ndry_run = [\"bin/x\"]", "dry_run's program"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := scheduleJobs(t, tc.body)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestScheduleUnknownKey_TableNameInAnyCase(t *testing.T) {
	cfg, err := DecodeStrict([]byte("[[Schedule.job]]\nname = \"a\"\ncommand = [\"x\"]\nevery = \"1h\"\ndestrutive = true\n"))
	if err != nil || len(cfg.Schedule.Jobs) != 1 {
		t.Fatalf("jobs = %+v, %v", cfg.Schedule.Jobs, err)
	}
	if _, err := cfg.ScheduleJobs(); err == nil || !strings.Contains(err.Error(), "destrutive") {
		t.Errorf("err = %v, want the unknown key named", err)
	}
}

func TestScheduleNext(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone data")
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ny)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// 2026-12-24 is a Thursday.
	for _, tc := range []struct {
		job         ScheduleJob
		after, want string
	}{
		{ScheduleJob{Every: "7d"}, "2026-12-24 06:18", "2026-12-31 06:18"},
		{ScheduleJob{Every: "2w"}, "2026-12-24 06:18", "2027-01-07 06:18"},
		{ScheduleJob{Every: "90m"}, "2026-12-24 06:18", "2026-12-24 07:48"},
		{ScheduleJob{At: "07:00"}, "2026-12-24 06:18", "2026-12-24 07:00"},
		{ScheduleJob{At: "06:18"}, "2026-12-24 06:18", "2026-12-25 06:18"},
		{ScheduleJob{At: "sun 03:00"}, "2026-12-24 06:18", "2026-12-27 03:00"},
		{ScheduleJob{At: "Thu 03:00"}, "2026-12-24 06:18", "2026-12-31 03:00"},
		{ScheduleJob{At: "mon,fri 23:59"}, "2026-12-24 06:18", "2026-12-25 23:59"},
		// Clocks change on 2027-03-14 at 02:00; the wall-clock time holds.
		{ScheduleJob{At: "09:00"}, "2027-03-13 09:00", "2027-03-14 09:00"},
	} {
		w, err := tc.job.When()
		if err != nil {
			t.Fatalf("%+v: %v", tc.job, err)
		}
		if got := w.Next(at(tc.after)); !got.Equal(at(tc.want)) {
			t.Errorf("%s%s after %s = %s, want %s", tc.job.Every, tc.job.At, tc.after, got, tc.want)
		}
	}
	for _, bad := range []ScheduleJob{
		{Every: "4m"}, {Every: "0d"}, {Every: "-1h"}, {Every: "400d"}, {Every: "9999w"}, {Every: "week"},
		{At: "24:00"}, {At: "3:00"}, {At: "03:60"}, {At: "sunday 03:00"}, {At: "sun, 03:00"}, {At: "sun  03:00"}, {At: "sun"},
	} {
		if _, err := bad.When(); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

// An interval as short as the agent's own must not miss every second look, and
// an at job must not start early, which would leave its slot to run it again.
func TestScheduleDueSlack(t *testing.T) {
	base := time.Date(2026, 12, 24, 3, 0, 2, 0, time.UTC)
	every, _ := ScheduleJob{Every: "5m"}.When()
	if !every.Due(base, base.Add(5*time.Minute-2*time.Second)) || every.Due(base, base.Add(3*time.Minute)) {
		t.Error("an every job is due from a minute before its interval ends")
	}
	at, _ := ScheduleJob{At: "04:00"}.When()
	if at.Due(base, time.Date(2026, 12, 24, 3, 59, 59, 0, time.UTC)) || !at.Due(base, time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)) {
		t.Error("an at job is due exactly from its slot")
	}
}

// A slot the clocks skip runs at the first time after the gap: never before
// the time the job names, and once.
func TestScheduleNext_SkippedLocalTime(t *testing.T) {
	const layout = "2006-01-02 15:04 -0700"
	for _, tc := range []struct{ zone, at, after, want, then string }{
		{"America/New_York", "02:30", "2027-03-13 12:00 -0500", "2027-03-14 03:00 -0400", "2027-03-15 02:30 -0400"},
		{"America/New_York", "02:00", "2027-03-14 01:59 -0500", "2027-03-14 03:00 -0400", "2027-03-15 02:00 -0400"},
		{"America/New_York", "sun 02:59", "2027-03-14 00:00 -0500", "2027-03-14 03:00 -0400", "2027-03-21 02:59 -0400"},
		{"America/New_York", "01:59", "2027-03-13 12:00 -0500", "2027-03-14 01:59 -0500", "2027-03-15 01:59 -0400"},
		{"America/New_York", "03:00", "2027-03-13 12:00 -0500", "2027-03-14 03:00 -0400", "2027-03-15 03:00 -0400"},
		{"Europe/Berlin", "02:30", "2027-03-27 12:00 +0100", "2027-03-28 03:00 +0200", "2027-03-29 02:30 +0200"},
		// Half an hour is skipped, from 02:00 to 02:30.
		{"Australia/Lord_Howe", "02:15", "2026-10-03 12:00 +1030", "2026-10-04 02:30 +1100", "2026-10-05 02:15 +1100"},
		// Midnight is skipped, so the hour before it is another day's.
		{"America/Sao_Paulo", "sun 00:30", "2018-11-03 12:00 -0300", "2018-11-04 01:00 -0200", "2018-11-11 00:30 -0200"},
	} {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Skip("no time zone data")
		}
		after, err := time.Parse(layout, tc.after)
		if err != nil {
			t.Fatal(err)
		}
		w, err := ScheduleJob{At: tc.at}.When()
		if err != nil {
			t.Fatal(err)
		}
		slot := w.Next(after.In(loc))
		if got := slot.Format(layout); got != tc.want {
			t.Errorf("%s in %s after %s = %s, want %s", tc.at, tc.zone, tc.after, got, tc.want)
		}
		if got := w.Next(slot).Format(layout); got != tc.then {
			t.Errorf("%s in %s, the slot after %s = %s, want %s", tc.at, tc.zone, tc.want, got, tc.then)
		}
	}
}
