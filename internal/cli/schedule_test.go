// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	failBootout      bool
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
			if f.failBootout {
				return fail("busy")
			}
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

func (f *scheduleFixture) jobs(t *testing.T) []config.ScheduleJob {
	t.Helper()
	jobs, err := config.LoadPath(f.configPath).ScheduleJobs()
	if err != nil {
		t.Fatal(err)
	}
	return jobs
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
	for _, args := range [][]string{{"run", "nope"}, {"run", "ok", "--dry-run"}, {"log", "nope"}, {"import", "--apply"}} {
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
	f.writeConfig(t, "[[schedule.job]]\nname = \"a\"\ncommand = [\"/usr/bin/touch\", \""+ran+"\"]\nevery = \"1h\"\n")
	f.install(t)
	const label = "com.example.prune"
	f.plist(t, label, `{"Label":"com.example.prune","ProgramArguments":["/usr/bin/prune"],"StartInterval":604800}`)
	for _, mode := range []os.FileMode{0o620, 0o666} {
		if err := os.Chmod(f.configPath, mode); err != nil { //nolint:gosec // G302: the test needs loose modes to prove they are refused
			t.Fatal(err)
		}
		for _, args := range [][]string{{"tick"}, {"run", "a"}, {"import", label, "--apply"}} {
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
	if len(f.jobs(t)) != 1 || !f.loaded[label] {
		t.Error("a refused import changed something")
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
			cmd := newLaunchInitCmd(nil)
			cmd.SetArgs(nil)
			cmd.SetOut(&bytes.Buffer{})
			return cmd.Execute()
		},
		"launch migrate": func(t *testing.T) error {
			return migrateLegacyExplicit(scheduleLegacyBoundary(t), nativeMigrationTxnOps()).Err
		},
		"automatic merge": func(t *testing.T) error {
			return migrateLegacyAutomatically(scheduleLegacyBoundary(t), config.Config{}, nativeMigrationTxnOps()).Err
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

// scheduleLegacyBoundary adds a claunch.conf beside the fixture's config.toml.
func scheduleLegacyBoundary(t *testing.T) *config.LegacyMigrationBoundary {
	t.Helper()
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(filepath.Dir(path))
	legacy := filepath.Join(base, "claunch", "claunch.conf")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("[defaults]\nmodel = \"sonnet\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	boundary, err := config.PrepareLegacyMigrationBoundary(config.EnvSnapshot{Home: os.Getenv("HOME"), XDGConfigHome: base, UserConfigHome: base}, config.NativeMigrationFS())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = boundary.Close() })
	return boundary
}

func TestScheduleImportLaunchAgent(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "# keep me")
	const label = "com.example.prune"
	path := f.plist(t, label, `{"Label":"com.example.prune","ProgramArguments":["/usr/bin/prune"],"StartInterval":604800}`)

	if _, err := f.run("import", label, "--apply"); ExitCode(err) != 2 || !strings.Contains(err.Error(), "schedule install") {
		t.Fatalf("apply with no agent: %v", err)
	}
	if len(f.jobs(t)) != 0 || !f.loaded[label] {
		t.Fatal("a refused import changed something")
	}
	f.install(t)
	out, err := f.run("import")
	if err != nil || !strings.Contains(out, "becomes: prune, every 7d") || strings.Contains(out, schedule.AgentLabel) {
		t.Fatalf("list: %q, %v", out, err)
	}
	if out, err := f.run("import", label); err != nil || !strings.Contains(out, "nothing changed") || len(f.jobs(t)) != 0 {
		t.Fatalf("preview: %q, %v", out, err)
	}

	// The unload fails: the job is declared, the error says both run, and
	// the same command finishes the move.
	f.failBootout = true
	if _, err := f.run("import", label, "--apply"); ExitCode(err) != 1 || !strings.Contains(err.Error(), "both will run") {
		t.Fatalf("failed unload: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the plist is gone although the unload failed")
	}
	f.failBootout = false
	if out, err := f.run("import", label, "--apply"); err != nil {
		t.Fatal(out, err)
	}
	if jobs := f.jobs(t); len(jobs) != 1 || jobs[0].Name != "prune" || jobs[0].Every != "7d" {
		t.Errorf("jobs = %+v", jobs)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || f.loaded[label] {
		t.Error("the original is still in place")
	}
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(f.configPath), "schedule", "imported", label+"-*.plist"))
	if len(backups) == 0 {
		t.Error("no copy was kept")
	}
	if raw, _ := os.ReadFile(f.configPath); !strings.HasPrefix(string(raw), "# keep me\n") {
		t.Errorf("config = %q", raw)
	}
}

// A block with a withheld argument must say so: pasted, it would run a wrong
// command. --apply writes the real one.
func TestScheduleImport_NotesWithheldArgument(t *testing.T) {
	f := newScheduleFixture(t)
	f.writeConfig(t, "")
	f.install(t)
	f.plist(t, "com.example.plain", `{"Label":"com.example.plain","ProgramArguments":["/usr/bin/true"],"StartInterval":3600}`)
	const label = "com.example.ping"
	f.plist(t, label, `{"Label":"com.example.ping","ProgramArguments":["/usr/bin/curl","--token","hunter2secret"],"StartInterval":3600}`)
	if out, err := f.run("import", "com.example.plain"); err != nil || strings.Contains(out, scheduleWithheldNote) {
		t.Errorf("nothing withheld: %q, %v", out, err)
	}
	for _, args := range [][]string{{"import"}, {"import", label}, {"import", label, "--json"}, {"import", label, "--apply"}} {
		if out, err := f.run(args...); err != nil || strings.Count(out, scheduleWithheldNote) != 1 || strings.Contains(out, "hunter2secret") {
			t.Errorf("%v: %q, %v", args, out, err)
		}
	}
	if jobs := f.jobs(t); len(jobs) != 1 || jobs[0].Command[2] != "hunter2secret" {
		t.Errorf("jobs = %+v", jobs)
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
	f.install(t)
	f.crontab = "# mine\n0 3 * * * /usr/bin/sweep \"$HOME/x\"\n0 4 * * * /usr/bin/other\n"
	out, err := f.run("import", "--json")
	var res scheduleImportDTO
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Entries) != 2 {
		t.Fatal(out, err)
	}
	id := res.Entries[0].ID
	if _, err := f.run("import", id, "--apply"); err == nil || !strings.Contains(err.Error(), "--name") {
		t.Fatalf("name clash: %v", err)
	}
	if out, err := f.run("import", id, "--name", "sweep-home", "--apply"); err != nil {
		t.Fatal(out, err)
	}
	if got := f.runner.Last(); got.Name != "crontab" || got.Input != "# mine\n0 4 * * * /usr/bin/other\n" {
		t.Errorf("wrote %+v", got)
	}
	if jobs := f.jobs(t); len(jobs) != 2 || jobs[1].Command[2] != `/usr/bin/sweep "$HOME/x"` || jobs[1].At != "03:00" {
		t.Errorf("jobs = %+v", jobs)
	}
}
