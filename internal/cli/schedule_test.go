// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/schedule"
)

// scheduleFixture is a macOS machine in a temp directory: a crontab, a
// LaunchAgents directory, and a launchd that knows which labels are loaded.
type scheduleFixture struct {
	home, configPath string
	crontab          string
	loaded           map[string]bool
	plists           map[string]string // path to plutil's JSON
	runner           *exec.FakeRunner
	stderr           bytes.Buffer // of the last run
}

func newScheduleFixture(t *testing.T) *scheduleFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PATH", os.Getenv("PATH")) // a run changes it; this restores it
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	f := &scheduleFixture{home: home, configPath: path, loaded: map[string]bool{}, plists: map[string]string{}}
	fail := func(stderr string) (string, error) {
		return "", &exec.CommandError{ExitCode: 1, Stderr: stderr, Err: errors.New("exit status 1")}
	}
	f.runner = &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		last := args[len(args)-1]
		label := filepath.Base(last)
		switch name + " " + args[0] {
		case "crontab -l":
			if f.crontab == "" {
				return fail("no crontab for me")
			}
			return strings.TrimRight(f.crontab, "\n"), nil
		case "plutil -convert":
			return f.plists[last], nil
		case "launchctl print":
			if !f.loaded[label] {
				return fail("not found")
			}
			return "state = waiting", nil
		case "launchctl bootout":
			delete(f.loaded, label)
		case "launchctl bootstrap":
			f.loaded[strings.TrimSuffix(label, ".plist")] = true
		}
		return "", nil
	}}
	oldAgent, oldExe, oldLook := scheduleAgent, scheduleExecutable, scheduleLookPath
	t.Cleanup(func() { scheduleAgent, scheduleExecutable, scheduleLookPath = oldAgent, oldExe, oldLook })
	scheduleAgent = func(r exec.Runner) (schedule.Agent, error) {
		a, err := schedule.DefaultAgent(r)
		a.GOOS = "darwin"
		return a, err
	}
	scheduleExecutable = func() (string, error) { return "/opt/forgectl", nil }
	scheduleLookPath = func(string) (string, error) { return "", errors.New("absent") }
	return f
}

func (f *scheduleFixture) writeConfig(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *scheduleFixture) run(args ...string) (string, error) {
	cmd := newScheduleCmd(module.Deps{Cfg: config.LoadPath(f.configPath), Runner: f.runner})
	var out bytes.Buffer
	cmd.SetOut(&out)
	f.stderr.Reset()
	cmd.SetErr(&f.stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func (f *scheduleFixture) plist(t *testing.T, label, asJSON string) string {
	t.Helper()
	path := filepath.Join(f.home, "Library", "LaunchAgents", label+".plist")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.plists[path] = asJSON
	f.loaded[label] = true
	return path
}

func (f *scheduleFixture) install(t *testing.T) {
	t.Helper()
	if out, err := f.run("install"); err != nil {
		t.Fatal(out, err)
	}
}

const scheduleTestConfig = `# keep me
[[schedule.job]]
name = "ok"
command = ["/bin/echo", "hello"]
at = "sun 03:00"
[[schedule.job]]
name = "bad"
command = ["/bin/sh", "-c", "echo out; exit 3"]
every = "7d"
[[schedule.job]]
name = "prune"
command = ["/bin/echo", "pruning"]
every = "7d"
destructive = true
dry_run = ["/bin/echo", "would prune"]
`

func TestScheduleRunListLog(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, scheduleTestConfig)
	if out, err := f.run("run", "ok"); err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("run ok: %q, %v", out, err)
	}
	if _, err := f.run("run", "bad"); ExitCode(err) != 1 {
		t.Errorf("run bad: %v", err)
	}
	if out, err := f.run("run", "prune"); err != nil || !strings.Contains(out, "would prune") || strings.Contains(out, "pruning") {
		t.Errorf("run prune: %q, %v", out, err)
	}
	for _, args := range [][]string{{"run", "nope"}, {"run", "ok", "--dry-run"}, {"log", "nope"}, {"import", "--name", "x"}} {
		if _, err := f.run(args...); ExitCode(err) != 2 {
			t.Errorf("%v: %v, want exit 2", args, err)
		}
	}
	out, err := f.run("list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"not installed", "ok  at sun 03:00  live", "failed (exit 3)", "runs: /bin/echo 'would prune'", "ok (exit 0), dry run"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
	out, err = f.run("list", "--json")
	var list scheduleListDTO
	if err != nil || json.Unmarshal([]byte(out), &list) != nil || len(list.Jobs) != 3 {
		t.Fatalf("%v\n%s", err, out)
	}
	if j := list.Jobs[1]; j.Exit == nil || *j.Exit != 3 || j.Outcome != "failed" || j.Next == nil || j.Trigger != "manual" {
		t.Errorf("bad = %+v", j)
	}
	if out, err := f.run("log", "bad", "-n", "3"); err != nil || !strings.Contains(out, "out") || !strings.Contains(out, "failed, exit 3") {
		t.Errorf("log: %q, %v", out, err)
	}
}

func TestScheduleInvalidConfigExits2(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, strings.Replace(scheduleTestConfig, "at =", "att =", 1))
	for _, verb := range []string{"tick", "list", "install", "import"} {
		if _, err := f.run(verb); ExitCode(err) != 2 || !strings.Contains(err.Error(), "att") {
			t.Errorf("%s: %v", verb, err)
		}
	}
	if _, err := f.run("uninstall"); err != nil {
		t.Errorf("uninstall must not need a valid config: %v", err)
	}
}

// TestScheduleRefusesConfigOthersCanWrite: a job is a command, so a file
// another account could have written must start none.
func TestScheduleRefusesConfigOthersCanWrite(t *testing.T) {
	f := newScheduleFixture(t)
	ran := filepath.Join(f.home, "ran")
	f.writeConfig(t, "[[schedule.job]]\nname = \"a\"\ncommand = [\"touch\", \""+ran+"\"]\nevery = \"1h\"\n")
	f.install(t)
	for _, mode := range []os.FileMode{0o620, 0o666} {
		if err := os.Chmod(f.configPath, mode); err != nil { //nolint:gosec // G302: the test needs loose modes to prove they are refused
			t.Fatal(err)
		}
		for _, args := range [][]string{{"tick"}, {"run", "a"}} {
			if _, err := f.run(args...); ExitCode(err) != 2 || !strings.Contains(err.Error(), "writable by group or other") {
				t.Errorf("%04o %v: %v", mode, args, err)
			}
		}
		if _, err := f.run("list"); err != nil {
			t.Errorf("%04o list must still show the jobs: %v", mode, err)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the job ran")
	}
	if err := os.Chmod(f.configPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run("run", "a"); err != nil {
		t.Errorf("mode 0600: %v", err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("mode 0600: the job did not run: %v", err)
	}
}

// TestConfigWritersKeepUntrustedJobsRefused: every writer leaves a private
// file, which must not turn jobs another account could have written into
// trusted ones.
func TestConfigWritersKeepUntrustedJobsRefused(t *testing.T) {
	const job = "[[schedule.job]]\nname = \"a\"\ncommand = [\"true\"]\nevery = \"1h\"\n"
	for name, rewrite := range map[string]func(t *testing.T) error{
		"init": func(*testing.T) error {
			cmd := newInitCmd(module.Deps{})
			cmd.SetArgs(nil)
			cmd.SetOut(&bytes.Buffer{})
			return cmd.Execute()
		},
		"launch init": func(*testing.T) error {
			cmd := newLaunchInitCmd()
			cmd.SetArgs(nil)
			cmd.SetOut(&bytes.Buffer{})
			return cmd.Execute()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			f.writeConfig(t, job)
			if err := os.Chmod(f.configPath, 0o664); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is refused
				t.Fatal(err)
			}
			if err := rewrite(t); err == nil || !strings.Contains(err.Error(), "[[schedule.job]]") {
				t.Errorf("err = %v, want a refusal naming [[schedule.job]]", err)
			}
			got, err := os.ReadFile(f.configPath)
			if err != nil || string(got) != job {
				t.Errorf("config.toml changed: %q, %v", got, err)
			}
			if _, err := f.run("run", "a"); ExitCode(err) != 2 {
				t.Errorf("the job is trusted after the rewrite: %v", err)
			}
			if err := os.Chmod(f.configPath, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := rewrite(t); err != nil {
				t.Errorf("mode 0600: %v", err)
			}
		})
	}
}

// importOne previews one entry, as text and as JSON.
func (f *scheduleFixture) importOne(t *testing.T, args ...string) (string, scheduleCandidateDTO) {
	t.Helper()
	args = append([]string{"import"}, args...)
	text, err := f.run(args...)
	if err != nil {
		t.Fatal(text, err)
	}
	out, err := f.run(append(args, "--json")...)
	var res scheduleImportDTO
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Entries) != 1 {
		t.Fatal(out, err)
	}
	return text, res.Entries[0]
}

// pasted is the one job that text, pasted into an empty config.toml, declares.
func pasted(t *testing.T, text string) config.ScheduleJob {
	t.Helper()
	cfg, err := config.DecodeStrict([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := cfg.ScheduleJobs()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("%+v, %v", jobs, err)
	}
	return jobs[0]
}

// TestScheduleImport_OnlyReads: import must run no command that changes a
// crontab or an agent, and leave the files alone.
func TestScheduleImport_OnlyReads(t *testing.T) {
	f := newScheduleFixture(t)
	const cfg = "# keep me"
	f.writeConfig(t, cfg)
	const label = "com.example.prune"
	path := f.plist(t, label, `{"Label":"com.example.prune","ProgramArguments":["/usr/bin/prune"],"StartInterval":604800}`)
	f.crontab = "0 3 * * * /usr/bin/sweep\n"

	if out, err := f.run("import"); err != nil || !strings.Contains(out, "becomes: prune, every 7d") || !strings.Contains(out, "becomes: sweep, at 03:00") {
		t.Fatalf("list: %q, %v", out, err)
	}
	out, entry := f.importOne(t, label)
	if job := pasted(t, entry.Block); job.Name != "prune" || job.Every != "7d" || job.Command[0] != "/usr/bin/prune" {
		t.Errorf("job = %+v", job)
	}
	for _, want := range []string{entry.Block, "Nothing was changed", "first run", "launchctl bootout gui/", "/" + label + "`", "move " + path, entry.SwitchOff} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if _, err := f.run("import", label, "--apply"); err == nil {
		t.Error("--apply is still accepted")
	}

	for _, c := range f.runner.Calls {
		switch verb := c.Name + " " + c.Args[0]; verb {
		case "crontab -l", "plutil -convert", "launchctl print":
		default:
			t.Errorf("import ran %q", verb)
		}
	}
	if raw, err := os.ReadFile(f.configPath); err != nil || string(raw) != cfg {
		t.Errorf("config = %q, %v", raw, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
}

// A block with a withheld argument must say so: pasted as it is, it would run
// a wrong command.
func TestScheduleImport_NotesWithheldArgument(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "")
	f.plist(t, "com.example.plain", `{"Label":"com.example.plain","ProgramArguments":["/usr/bin/true"],"StartInterval":3600}`)
	const label = "com.example.ping"
	f.plist(t, label, `{"Label":"com.example.ping","ProgramArguments":["/usr/bin/curl","--token","hunter2secret"],"StartInterval":3600}`)
	if out, err := f.run("import", "com.example.plain"); err != nil || strings.Contains(out, scheduleWithheldNote) {
		t.Errorf("nothing withheld: %q, %v", out, err)
	}
	for _, args := range [][]string{{"import"}, {"import", label}, {"import", label, "--json"}} {
		if out, err := f.run(args...); err != nil || strings.Count(out, scheduleWithheldNote) != 1 || strings.Contains(out, "hunter2secret") {
			t.Errorf("%v: %q, %v", args, out, err)
		}
	}
}

// Jobs find their programs in the agent's PATH, so a directory there that
// others can write is as much a warning as a writable forgectl.
func TestScheduleInstall_WarnsOfWritablePathDirectory(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "")
	bin := filepath.Join(f.home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	f.install(t)
	if strings.Contains(f.stderr.String(), bin) {
		t.Errorf("warned of a private directory: %s", f.stderr.String())
	}
	if err := os.Chmod(bin, 0o777); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is reported
		t.Fatal(err)
	}
	f.install(t)
	if !strings.Contains(f.stderr.String(), bin+" can be changed by another user") {
		t.Errorf("no warning for %s: %s", bin, f.stderr.String())
	}
}

func TestScheduleImportCrontabLine(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "[[schedule.job]]\nname = \"sweep\"\ncommand = [\"x\"]\nevery = \"1h\"\n")
	f.crontab = "# mine\n0 3 * * * /usr/bin/sweep \"$HOME/x\"\n0 4 * * * /usr/bin/other\n"
	out, err := f.run("import", "--json")
	var res scheduleImportDTO
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Entries) != 2 {
		t.Fatal(out, err)
	}
	id := res.Entries[0].ID
	// Two jobs with one name would stop every job once the block is pasted.
	const clash = "already declares a job named sweep"
	if out, _ := f.importOne(t, id); !strings.Contains(out, clash) {
		t.Errorf("no note on the name clash:\n%s", out)
	}
	out, entry := f.importOne(t, id, "--name", "sweep-home")
	if strings.Contains(out, clash) || !strings.Contains(out, "crontab -e") {
		t.Errorf("preview:\n%s", out)
	}
	if job := pasted(t, entry.Block); job.Name != "sweep-home" || job.Command[2] != `/usr/bin/sweep "$HOME/x"` || job.At != "03:00" {
		t.Errorf("job = %+v", job)
	}
}

// TestScheduleRun_PrintsWhatLogPrints: run's output reaches a terminal or an
// agent's transcript just as log's does, so it gets the same treatment.
func TestScheduleRun_PrintsWhatLogPrints(t *testing.T) {
	f := newScheduleFixture(t)
	script := filepath.Join(f.home, "job.sh")
	// The secret and the key block are fake. No newline ends the output, and
	// one line arrives in two writes.
	body := `printf 'plain\n\033]0;owned\007title\n'
printf 'password=hunt'; sleep 0.1; printf 'er2secret\n'
printf -- '-----BEGIN PRIVATE KEY-----\nTUlJRXZR\n-----END PRIVATE KEY-----\n'
awk 'BEGIN { for (i = 0; i < 3000; i++) printf "w"; print "" }'
printf 'err\n' >&2
printf 'no newline'
`
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeConfig(t, "[[schedule.job]]\nname = \"a\"\ncommand = [\"/bin/sh\", \""+script+"\"]\nevery = \"1h\"\n")
	ran, err := f.run("run", "a")
	if err != nil {
		t.Fatal(ran, err)
	}
	logged, err := f.run("log", "a")
	if err != nil {
		t.Fatal(logged, err)
	}
	for _, out := range []string{ran, logged} {
		for _, bad := range []string{"\x1b", "\a", "hunter2secret", "TUlJRXZR", strings.Repeat("w", 2000)} {
			if strings.Contains(out, bad) {
				t.Errorf("shows %q:\n%q", bad, out)
			}
		}
	}
	for _, want := range []string{"plain\n", "owned", "[redacted]\n", "err\n", "no newline\n"} {
		if !strings.Contains(ran, want) {
			t.Errorf("run lacks %q:\n%q", want, ran)
		}
	}
	// log puts a === line around the run; run ends with its own summary.
	logLines := strings.Split(strings.TrimSuffix(logged, "\n"), "\n")
	runLines := strings.Split(strings.TrimSuffix(ran, "\n"), "\n")
	if got, want := runLines[:len(runLines)-1], logLines[1:len(logLines)-1]; !slices.Equal(got, want) {
		t.Errorf("run printed\n%q\nlog printed\n%q", got, want)
	}
	if last := runLines[len(runLines)-1]; !strings.HasSuffix(last, " a: ok") {
		t.Errorf("last line = %q", last)
	}
}

// An unfinished key block withholds the rest of the job's output, not
// forgectl's own line on how the run ended.
func TestScheduleRun_SummaryAfterUnclosedKeyBlock(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "[[schedule.job]]\nname = \"a\"\ncommand = [\"/bin/echo\", \"-----BEGIN PRIVATE KEY-----\"]\nevery = \"1h\"\n")
	out, err := f.run("run", "a")
	if err != nil || !strings.HasPrefix(out, "[redacted]\n") || !strings.HasSuffix(out, " a: ok\n") {
		t.Errorf("%q, %v", out, err)
	}
}

// The note on why a run ended must not share a line with a credential the job
// left unfinished: log withholds whole lines.
func TestScheduleLog_StopNoteAfterUnfinishedLine(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"credential, no newline", "printf 'password=hunter2secret'; sleep 5", "[redacted]\nforgectl: stopped after 1s (timeout_seconds)\n"},
		{"ended line", "echo plain; sleep 5", "plain\nforgectl: stopped after 1s (timeout_seconds)\n"},
		{"no output", "sleep 5", "live)\nforgectl: stopped after 1s (timeout_seconds)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduleFixture(t)
			f.writeConfig(t, "[[schedule.job]]\nname = \"a\"\ncommand = [\"/bin/sh\", \"-c\", \""+tc.script+"\"]\nevery = \"1h\"\ntimeout_seconds = 1\n")
			if out, err := f.run("run", "a"); err == nil {
				t.Fatalf("the run did not time out: %q", out)
			}
			out, err := f.run("log", "a")
			if err != nil || !strings.Contains(out, tc.want) || strings.Contains(out, "hunter2secret") {
				t.Errorf("%q, %v; want %q", out, err, tc.want)
			}
		})
	}
}

// A block pasted as import prints it must not run with the marker in place of
// the argument that was withheld.
func TestScheduleImport_PastedBlockWithMarkerRunsNothing(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "")
	ran := filepath.Join(f.home, "ran")
	f.plist(t, "com.example.ping", `{"Label":"com.example.ping","ProgramArguments":["/usr/bin/touch","`+ran+`","--token","hunter2secret"],"StartInterval":3600}`)
	_, entry := f.importOne(t, "com.example.ping")
	f.writeConfig(t, entry.Block)
	for _, args := range [][]string{{"run", "ping"}, {"tick"}, {"list"}} {
		if _, err := f.run(args...); ExitCode(err) != 2 || !strings.Contains(err.Error(), "command element 4 holds [redacted-arg]") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the job ran")
	}
}

func TestScheduleHelp_WithholdingIsBestEffort(t *testing.T) {
	f := newScheduleFixture(t)
	for _, verb := range []string{"list", "import"} {
		if out, err := f.run(verb, "--help"); err != nil || !strings.Contains(out, "best effort") {
			t.Errorf("%s --help: %v\n%s", verb, err, out)
		}
	}
}

func TestScheduleJobEnvExecutionAndRedaction(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, `[[schedule.job]]
name = "with-env"
command = ["/bin/sh", "-c", "printf '%s' \"$CUSTOM_JOB_VAR\""]
every = "1h"
env = { CUSTOM_JOB_VAR = "injected-ok" }
`)
	out, err := f.run("run", "with-env")
	if err != nil || !strings.Contains(out, "injected-ok") {
		t.Fatalf("run with-env: %q, %v", out, err)
	}

	// forgectl config and schedule list never display job env values.
	cfgCmd := newConfigCmd(module.Deps{Cfg: config.LoadPath(f.configPath), Runner: f.runner})
	var cfgOut bytes.Buffer
	cfgCmd.SetOut(&cfgOut)
	if err := cfgCmd.Execute(); err != nil {
		t.Fatalf("config: %v", err)
	}
	listOut, err := f.run("list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Contains(cfgOut.String(), "injected-ok") || strings.Contains(listOut, "injected-ok") {
		t.Errorf("display output leaked job env value:\nconfig:\n%s\nlist:\n%s", cfgOut.String(), listOut)
	}

	// [redacted-arg] in env is refused with exit 2.
	f.writeConfig(t, `[[schedule.job]]
name = "bad-env"
command = ["/bin/true"]
every = "1h"
env = { API_KEY = "[redacted-arg]" }
`)
	if _, err := f.run("run", "bad-env"); ExitCode(err) != 2 || !strings.Contains(err.Error(), "[redacted-arg]") {
		t.Errorf("run bad-env: %v, want exit 2 naming [redacted-arg]", err)
	}
}
