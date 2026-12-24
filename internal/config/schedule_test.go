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
	dry := func(argv string) string {
		return "name = \"a\"\ncommand = [" + argv + "]\nevery = \"1h\"\ndestructive = true\ndry_run_flag = \"-n\""
	}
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
		{"flag alone", ok + "dry_run_flag = \"-n\"", "destructive = true"},
		{"destructive with no way to run dry", ok + "destructive = true", "dry_run_flag"},
		{"destructive, enabled, no flag", ok + "destructive = true\nenabled = true", ""},
		{"destructive with flag", ok + "destructive = true\ndry_run_flag = \"--dry-run\"", ""},
		{"flag is not a flag", ok + "destructive = true\ndry_run_flag = \"dry\"", "one flag"},
		{"flag after --", "name = \"a\"\ncommand = [\"x\", \"--\", \"y\"]\nevery = \"1h\"\ndestructive = true\ndry_run_flag = \"-n\"", "holds a --"},
		{"flag after sh -c", "name = \"a\"\ncommand = [\"/bin/sh\", \"-c\", \"rm x\"]\nevery = \"1h\"\ndestructive = true\ndry_run_flag = \"-n\"", "-c string"},
		{"flag after env bash -lc", "name = \"a\"\ncommand = [\"env\", \"bash\", \"-lc\", \"rm x\"]\nevery = \"1h\"\ndestructive = true\ndry_run_flag = \"-n\"", "-c string"},
		{"flag after a shell script", "name = \"a\"\ncommand = [\"bash\", \"/x.sh\"]\nevery = \"1h\"\ndestructive = true\ndry_run_flag = \"-n\"", ""},
		{"flag after csh -c", dry(`"/bin/csh", "-c", "rm x"`), "-c string"},
		{"flag after a versioned shell", dry(`"bash-5.2", "-c", "rm x"`), "-c string"},
		{"flag after fish --command", dry(`"fish", "--command", "rm x"`), "-c string"},
		{"a script's own -c", dry(`"bash", "/opt/prune.sh", "-c", "conf"`), ""},
		{"a script's own -c after shell options", dry(`"bash", "-eo", "pipefail", "/opt/prune.sh", "-c", "conf"`), ""},
		{"flag after bash -eo pipefail -c", dry(`"bash", "-eo", "pipefail", "-c", "rm x"`), "-c string"},
		{"flag after bash --rcfile F -c", dry(`"bash", "--rcfile", "/x", "-c", "rm x"`), "-c string"},
		{"flag after bash +O extglob -c", dry(`"bash", "+O", "extglob", "-c", "rm x"`), "-c string"},
		{"flag after fish -C init -c", dry(`"fish", "-C", "true", "-c", "rm x"`), "-c string"},
		{"flag after a script that runs sh -c", dry(`"bash", "/lock.sh", "sh", "-c", "rm x"`), "-c string"},
		{"flag after python -c", dry(`"python3", "-c", "x"`), "inline code"},
		{"flag after python -X dev -Bc", dry(`"python3.12", "-X", "dev", "-Bc", "x"`), "inline code"},
		{"python script's own -c", dry(`"python3", "-Wonce", "/x.py", "-c", "conf"`), ""},
		{"flag after perl -ne", dry(`"perl", "-MList::Util", "-ne", "x"`), "inline code"},
		{"perl script's own -e", dry(`"perl", "-MFile::Temp", "/x.pl", "-e", "x"`), ""},
		{"flag after ruby -e", dry(`"ruby", "-r", "json", "-e", "x"`), "inline code"},
		{"ruby script's own -e", dry(`"ruby", "-rset", "/x.rb", "-e", "x"`), ""},
		{"flag after node --eval", dry(`"env", "node", "-r", "fs", "--eval=x"`), "inline code"},
		{"node script's own -e", dry(`"node", "/x.js", "-e", "x"`), ""},
		{"flag after env -S", dry(`"env", "-S", "sh -c 'rm x'"`), "env -S"},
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
