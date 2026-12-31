// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
)

func TestJudge(t *testing.T) {
	now := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	jobs := []config.ScheduleJob{{Name: "a", Command: []string{"x"}, Every: "1h"}, {Name: "b", Command: []string{"x"}, Every: "24h"}}
	fresh := JobState{FirstSeen: now, LastStart: now, Outcome: OutcomeOK}
	working := AgentStatus{Kind: "launchd", Installed: true, Loaded: true}
	late := JobState{FirstSeen: now.Add(-2 * time.Hour), Outcome: OutcomeOK}
	// A recorded job carries its schedule.
	for _, st := range []*JobState{&fresh, &late} {
		st.Schedule = "every 1h"
	}
	day := fresh
	day.Schedule = "every 24h"
	for _, tc := range []struct {
		name         string
		states       map[string]JobState
		agent        AgentStatus
		settled      bool
		failed, warn bool
		detail       string
	}{
		{"healthy", map[string]JobState{"a": fresh, "b": day}, working, true, false, false, "2 job(s)"},
		{"not seen yet", nil, working, false, false, false, "2 job(s)"},
		{"never seen", map[string]JobState{"b": day}, working, true, false, true, "never seen by the agent: a"},
		{"unseen behind a running job", map[string]JobState{"b": {Schedule: "every 24h", FirstSeen: now, LastStart: now, Outcome: OutcomeRunning}}, working, true, false, false, "2 job(s)"},
		{"failed", map[string]JobState{"a": {FirstSeen: now, LastStart: now, Outcome: OutcomeFailed, Exit: 3}}, working, false, true, false, "a: failed (exit 3)"},
		{"failed outranks no agent", map[string]JobState{"a": {FirstSeen: now, LastStart: now, Outcome: OutcomeTimeout, Exit: -1}}, AgentStatus{}, false, true, false, "a: timeout"},
		{"no agent", nil, AgentStatus{Installed: true}, true, false, true, "no agent"},
		{"no agent support", map[string]JobState{"a": fresh, "b": day}, AgentStatus{Kind: "none"}, true, false, false, "forgectl schedule tick"},
		{"no agent support, just declared", nil, AgentStatus{Kind: "none"}, false, false, false, "forgectl schedule tick"},
		{"no agent support, overdue", map[string]JobState{"a": late, "b": day}, AgentStatus{Kind: "none"}, true, false, true, "overdue: a"},
		{"no agent support, never ticked", nil, AgentStatus{Kind: "none"}, true, false, true, "never seen by a tick: a, b"},
		{"no agent support, failed", map[string]JobState{"a": {FirstSeen: now, LastStart: now, Outcome: OutcomeFailed, Exit: 3}}, AgentStatus{Kind: "none"}, true, true, false, "a: failed (exit 3)"},
		{"overdue", map[string]JobState{"a": late, "b": fresh}, working, false, false, true, "overdue: a"},
		{"waiting behind a running job", map[string]JobState{"a": late, "b": {FirstSeen: now, LastStart: now, Outcome: OutcomeRunning}}, working, false, false, false, "2 job(s)"},
		{"running long dead", map[string]JobState{"b": {FirstSeen: now, LastStart: now.Add(-2 * time.Hour), Outcome: OutcomeRunning}}, working, false, true, false, "b: interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sts, err := Statuses(jobs, tc.states, now)
			if err != nil {
				t.Fatal(err)
			}
			v := Judge(sts, tc.agent, tc.settled)
			if v.Failed != tc.failed || v.Warn != tc.warn || !strings.Contains(v.Detail, tc.detail) {
				t.Errorf("got %+v", v)
			}
			if tc.agent.Kind == "none" {
				if strings.Contains(v.Detail+v.Hint, "schedule install") || strings.Contains(v.Hint, "agent") {
					t.Errorf("names an agent this system cannot have: %+v", v)
				}
				if v.Warn && !strings.Contains(v.Hint, "forgectl schedule tick") {
					t.Errorf("hint = %q, want schedule tick named", v.Hint)
				}
			}
		})
	}
}

func TestSettled(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	old, recent := filepath.Join(dir, "old"), filepath.Join(dir, "recent")
	for path, at := range map[string]time.Time{old: now.Add(-time.Hour), recent: now.Add(-5 * time.Minute)} {
		if err := errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		cfg, agent string
		want       bool
	}{{old, old, true}, {recent, old, false}, {old, recent, false}, {old, filepath.Join(dir, "absent"), false}} {
		if got := Settled(now, tc.cfg, AgentStatus{Path: tc.agent}); got != tc.want {
			t.Errorf("config %s, agent %s: %v", filepath.Base(tc.cfg), filepath.Base(tc.agent), got)
		}
	}
	// With no agent there is only the config to wait for.
	for cfg, want := range map[string]bool{old: true, recent: false} {
		if got := Settled(now, cfg, AgentStatus{Kind: "none"}); got != want {
			t.Errorf("config %s, no agent support: %v", filepath.Base(cfg), got)
		}
	}
}

// cron runs a job whether or not its user is logged in; a user timer does not.
func TestFind_LinuxNotesLinger(t *testing.T) {
	for _, tc := range []struct{ out, want string }{{"Linger=yes\n", "`); it is on now"}, {"Linger=no\n", "it is off now"}, {"", "could not be read"}} {
		a, fake := testAgent(t, "linux", func(name string, _ []string) (string, error) {
			switch {
			case name == "crontab":
				return "0 3 * * * /usr/bin/prune\n@reboot /usr/bin/other", nil
			case tc.out == "":
				return "", errors.New("no user session")
			}
			return tc.out, nil
		})
		found, _ := Importer{Agent: a}.Find(t.Context())
		if len(found) != 2 {
			t.Fatalf("found %+v", found)
		}
		notes := strings.Join(found[0].Notes, "\n")
		for _, want := range []string{"stops when you log out", "loginctl enable-linger", tc.want, "in the background is ended when the command exits"} {
			if !strings.Contains(notes, want) {
				t.Errorf("%q: notes lack %q:\n%s", tc.out, want, notes)
			}
		}
		if len(found[1].Notes) != 0 {
			t.Errorf("an entry that cannot be imported has notes: %q", found[1].Notes)
		}
		if got := fake.Last(); !slices.Equal(got.Args, []string{"show-user", "501", "--property=Linger"}) {
			t.Errorf("asked %v", got)
		}
	}
}

func TestShownArgv(t *testing.T) {
	// A fake token, built so no scanner takes this file for a leak.
	token := "ghp_" + strings.Repeat("a1B2", 9)
	got := ShownArgv([]string{"curl", "--token", "hunter2secret", "https://example.com/ping", "-o", "/tmp/x", token})
	want := []string{"curl", "--token", "[redacted-arg]", "https://example.com/ping", "-o", "/tmp/x", "[redacted-arg]"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	for _, tc := range []struct {
		argv []string
		hide bool
	}{
		{[]string{"curl", "-u", "me:s3cretpw"}, true},
		{[]string{"curl", "-sume:s3cretpw"}, true},
		{[]string{"/usr/bin/mysqldump", "-phunter2pass"}, true},
		{[]string{"/bin/sh", "-c", "mysql -u me -phunter2pass db"}, true},
		{[]string{"sshpass", "-p", "hunter2pass"}, true},
		{[]string{"/usr/bin/sshpass", "-v", "-phunter2pass"}, true},
		{[]string{"sshpass", "-P", "PIN code", "-p", "hunter2pass"}, true},
		{[]string{"/bin/sh", "-c", "sshpass -p hunter2pass ssh host"}, true},
		{[]string{"sshpass", "-p", "one", "mysql", "-ptwo"}, true},
		{[]string{"sshpass", "-f", "/pw", "ssh", "-p", "2222"}, false},
		{[]string{"redis-cli", "-h", "host", "-a", "hunter2pass"}, true},
		{[]string{"redis-cli", "-n", "2"}, false},
		{[]string{"curl", "-d", "x", "https://hooks.slack.com/" + "services/T0/B0/abc"}, true},
		{[]string{"notify", "https://hooks.slack.com/" + "services/T0/B0/abc", "https://hooks.slack.com/" + "workflows/T0/def"}, true},
		{[]string{"curl", "https://slack.com/services/x"}, false},
		{[]string{"curl", "https://discord.com/" + "api/webhooks/123/abc"}, true},
		{[]string{"curl", "https://discordapp.com/" + "api/v10/webhooks/123/abc"}, true},
		{[]string{"curl", "https://discord.com/api/v10/gateway"}, false},
		{[]string{"rsync", "-u", "host:/a"}, false},
		{[]string{"mkdir", "-p", "/a"}, false},
		{[]string{"serve", "-p8080"}, false},
	} {
		if last := ShownArgv(tc.argv)[len(tc.argv)-1]; (last == "[redacted-arg]") != tc.hide {
			t.Errorf("%q shows %q", tc.argv, last)
		}
	}
}

func testAgent(t *testing.T, goos string, run func(string, []string) (string, error)) (Agent, *exec.FakeRunner) {
	t.Helper()
	home := t.TempDir()
	fake := &exec.FakeRunner{RunFunc: run}
	return Agent{GOOS: goos, Runner: fake, UID: 501, Home: home, ConfigHome: filepath.Join(home, ".config"), Program: "/opt/my tools/100%/forgectl", Store: Store{Dir: filepath.Join(home, "schedule")}}, fake
}

func TestSystemdAgent(t *testing.T) {
	active := false
	a, fake := testAgent(t, "linux", func(_ string, args []string) (string, error) {
		switch args[1] {
		case "restart":
			active = true
		case "disable":
			active = false
		case "is-active":
			if !active {
				return "", errors.New("inactive")
			}
		}
		return "", nil
	})
	a.XDGConfigHome = a.ConfigHome
	if a.Status(t.Context()).Working() {
		t.Fatal("working before install")
	}
	for i, want := range []string{"installed", "already installed"} {
		if got, err := a.Install(t.Context()); err != nil || string(got) != want {
			t.Fatalf("install %d = %q, %v", i, got, err)
		}
	}
	unit, err := os.ReadFile(a.unitPath(".service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart=:"/opt/my tools/100%%/forgectl" schedule tick`, `Environment="XDG_CONFIG_HOME=`, "Type=oneshot"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if !a.Status(t.Context()).Working() {
		t.Error("not working after install")
	}
	a.Program = "/elsewhere/forgectl"
	if got, err := a.Install(t.Context()); err != nil || got != "updated" {
		t.Errorf("reinstall = %q, %v", got, err)
	}
	if did, err := a.Uninstall(t.Context()); !did || err != nil {
		t.Errorf("uninstall = %v, %v", did, err)
	}
	if did, err := a.Uninstall(t.Context()); did || err != nil {
		t.Errorf("second uninstall = %v, %v", did, err)
	}
	if active || len(fake.Calls) == 0 {
		t.Error("the timer is still active")
	}
	a.GOOS = "freebsd"
	if _, err := a.Install(t.Context()); !errors.Is(err, ErrNoAgent) {
		t.Errorf("freebsd install: %v", err)
	}
}

func TestLaunchdAgentPlist(t *testing.T) {
	a, _ := testAgent(t, "darwin", nil)
	files, err := a.Files()
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	s := string(files[0].Data)
	for _, want := range []string{"<string>" + AgentLabel + "</string>", "<string>schedule</string>\n    <string>tick</string>", "<key>StartInterval</key>\n  <integer>300</integer>"} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q", want)
		}
	}
	if strings.Contains(s, "WatchPaths") {
		t.Error("plist watches paths")
	}
}

func TestReadPlist(t *testing.T) {
	base := `"Label":"com.example.Prune_Notes","ProgramArguments":["/usr/local/bin/prune","--days","14"]`
	for _, tc := range []struct{ name, extra, every, at, refusal string }{
		{"interval", `"StartInterval":604800`, "7d", "", ""},
		{"daily", `"StartCalendarInterval":{"Hour":3,"Minute":5}`, "", "03:05", ""},
		{"weekdays", `"StartCalendarInterval":[{"Hour":3,"Minute":5,"Weekday":7},{"Hour":3,"Minute":5,"Weekday":3}]`, "", "sun,wed 03:05", ""},
		{"hourly", `"StartCalendarInterval":{"Minute":10}`, "1h", "", ""},
		{"no minute is every minute", `"StartCalendarInterval":{"Hour":3}`, "", "", "StartCalendarInterval"},
		{"monthly", `"StartCalendarInterval":{"Hour":3,"Minute":5,"Day":1}`, "", "", "StartCalendarInterval"},
		{"two times", `"StartCalendarInterval":[{"Hour":3,"Minute":5},{"Hour":4,"Minute":5}]`, "", "", "StartCalendarInterval"},
		{"too often", `"StartInterval":30`, "", "", "5m to 366d"},
		{"path only env", `"StartInterval":3600,"EnvironmentVariables":{"PATH":"/opt/homebrew/bin:/usr/bin"}`, "1h", "", ""},
		{"path and home env", `"StartInterval":3600,"EnvironmentVariables":{"PATH":"/usr/bin","HOME":"/Users/test"}`, "1h", "", ""},
		{"environment", `"StartInterval":3600,"EnvironmentVariables":{"TOKEN":"s3cret"}`, "", "", "EnvironmentVariables"},
		{"path plus custom env", `"StartInterval":3600,"EnvironmentVariables":{"PATH":"/usr/bin","TOKEN":"s3cret"}`, "", "", "EnvironmentVariables"},
		{"no schedule", `"RunAtLoad":true`, "", "", "no schedule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Candidate{ID: "com.example.Prune_Notes"}
			readPlist(&c, []byte("{"+base+","+tc.extra+"}"))
			if tc.refusal != "" {
				if !strings.Contains(c.Refusal, tc.refusal) || strings.Contains(c.Refusal, "s3cret") {
					t.Errorf("refusal = %q", c.Refusal)
				}
				return
			}
			want := config.ScheduleJob{Name: "prune-notes", Command: []string{"/usr/local/bin/prune", "--days", "14"}, Every: tc.every, At: tc.at, Dir: "/", TimeoutSeconds: 86400}
			if c.Refusal != "" || !reflect.DeepEqual(c.Job, want) {
				t.Errorf("got %+v (%s)", c.Job, c.Refusal)
			}
			if strings.Contains(tc.extra, "EnvironmentVariables") && !strings.Contains(strings.Join(c.Notes, "\n"), "EnvironmentVariables (PATH/HOME) is not kept") {
				t.Errorf("expected PATH/HOME note, got notes: %v", c.Notes)
			}
		})
	}
}

func TestParseCrontab(t *testing.T) {
	for _, tc := range []struct{ line, every, at, refusal string }{
		{"0 3 * * 0 /usr/bin/prune --x 'a b'", "", "sun 03:00", ""},
		{"30 9 * * mon-fri /usr/bin/prune", "", "mon,tue,wed,thu,fri 09:30", ""},
		{"5 4 * * * /usr/bin/prune", "", "04:05", ""},
		{"*/15 * * * * /usr/bin/prune", "15m", "", ""},
		{"0 */6 * * * /usr/bin/prune", "6h", "", ""},
		{"7 */24 * * * /usr/bin/prune", "", "00:07", ""},
		{"@weekly /usr/bin/prune", "", "sun 00:00", ""},
		{"*/7 * * * * /usr/bin/prune", "", "", "no equivalent"},
		{"* * * * * /usr/bin/prune", "", "", "no equivalent"},
		{"*/2 * * * * /usr/bin/prune", "", "", "5m"},
		{"0 3 1 * * /usr/bin/prune", "", "", "no equivalent"},
		{"0 3 * * 5-1 /usr/bin/prune", "", "", "no equivalent"},
		{"@reboot /usr/bin/prune", "", "", "no equivalent"},
		{"0 3 * * * /usr/bin/prune +%F", "", "", "%"},
		{"gibberish", "", "", "cron entry"},
	} {
		cs := parseCrontab("# a comment\n\n" + tc.line)
		if len(cs) != 1 {
			t.Fatalf("%s: %d entries", tc.line, len(cs))
		}
		c := cs[0]
		if tc.refusal != "" {
			if !strings.Contains(c.Refusal, tc.refusal) {
				t.Errorf("%s: refusal %q", tc.line, c.Refusal)
			}
			continue
		}
		if c.Refusal != "" || c.Job.Every != tc.every || c.Job.At != tc.at || c.Job.Name != "prune" || c.Job.Command[1] != "-c" {
			t.Errorf("%s: %+v (%s)", tc.line, c.Job, c.Refusal)
		}
	}
	cs := parseCrontab("0 1 * * * /a\nPATH=/x:/y\n0 2 * * * /b")
	if len(cs) != 2 || cs[0].Refusal != "" || !strings.Contains(cs[1].Refusal, "environment") {
		t.Errorf("a setting applies to the lines under it only: %+v", cs)
	}
}

func TestTOML_ReadsBack(t *testing.T) {
	job := config.ScheduleJob{
		Name:    "a",
		Command: []string{"/bin/sh", "-c", `echo "a\b" 'c' é #[x]`},
		At:      "sun 03:00",
		Dir:     `/a "b"`,
		Env:     map[string]string{"ALPHA": "1", "QUOTED": `x "y" \z`},
	}
	cfg, err := config.DecodeStrict([]byte(TOML(job)))
	if err != nil {
		t.Fatal(err)
	}
	if jobs, err := cfg.ScheduleJobs(); err != nil || len(jobs) != 1 || !reflect.DeepEqual(jobs[0], job) {
		t.Errorf("read back %+v, %v", jobs, err)
	}
}

func TestScheduleJobEnvValidation(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"bad key dash":   {"BAD-KEY": "1"},
		"bad key digit":  {"1KEY": "1"},
		"control value":  {"FOO": "bar\n"},
		"redacted value": {"TOKEN": "prefix-[redacted-arg]"},
	} {
		t.Run(name, func(t *testing.T) {
			sc := config.ScheduleConfig{Jobs: []config.ScheduleJob{{
				Name: "a", Command: []string{"/bin/true"}, Every: "1h", Env: env,
			}}}
			if err := sc.Validate(nil); err == nil {
				t.Fatalf("expected validation error for %v", env)
			}
		})
	}
}
