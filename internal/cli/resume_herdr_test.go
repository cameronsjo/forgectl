// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const testForgectl = "/opt/bin/forgectl"

// tabCall is the argument object of one `herdr-app do tab.new`.
type tabCall struct {
	Name, Space, Folder string
	Argv                []string
	Focus               *bool
}

// fakeHerdrApp answers herdr-app's read commands and records every tab.new.
// failTab, when positive, fails that tab.new call (1-based).
func fakeHerdrApp(t *testing.T, ls string, failTab int) (module.Deps, *[]tabCall) {
	t.Helper()
	prev := tabForgectl
	tabForgectl = func() (string, error) { return testForgectl, nil }
	t.Cleanup(func() { tabForgectl = prev })
	// On PATH rather than in FORGECTL_CLAUDE_BIN, which a tab would carry.
	fakeClaudeBin(t)
	t.Setenv("PATH", filepath.Dir(os.Getenv(envClaudeBin))+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(envClaudeBin, "")
	pinResumePaths(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	var tabs []tabCall
	run := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		switch cmd := name + " " + strings.Join(args[:min(2, len(args))], " "); cmd {
		case "herdr-app ls":
			return ls, nil
		case "herdr-app do tab.new":
			var c tabCall
			if len(args) != 3 || json.Unmarshal([]byte(args[2]), &c) != nil {
				t.Errorf("tab.new args are not one JSON object: %q", args)
			}
			tabs = append(tabs, c)
			if len(tabs) == failTab {
				return "", errors.New("exit status 1")
			}
			return `{"tab":"tb1"}`, nil
		default:
			t.Errorf("unexpected call %q", cmd)
			return "", errors.New("unexpected")
		}
	}}
	return module.Deps{Runner: run, Cfg: usageResumeConfig(false)}, &tabs
}

const localLS = `{"spaces":[{"id":"sp1","active":false,"machine":null,"tabs":[]},{"id":"sp2","active":true,"machine":null,"tabs":[]}]}`

func batchSessions(t *testing.T) []resume.Session {
	t.Helper()
	var out []resume.Session
	for _, c := range []string{"a", "b", "c"} {
		out = append(out, resume.Session{
			ID: strings.Repeat(c, 8) + "-0000-4000-8000-000000000000", Name: "work-" + c, Repo: "cc", Cwd: t.TempDir(), LastActive: time.Now(),
		})
	}
	return out
}

// pinScanByID makes a scan match a filter against ids and names, as the real
// one does, so several filters can each find their own session.
func pinScanByID(t *testing.T, sessions []resume.Session) {
	t.Helper()
	prev := scanSessions
	scanSessions = func(filter string, _ int) ([]resume.Session, error) {
		var out []resume.Session
		for _, s := range sessions {
			if strings.Contains(s.ID+" "+s.Name, filter) {
				out = append(out, s)
			}
		}
		return out, nil
	}
	t.Cleanup(func() { scanSessions = prev })
}

func pinPickMany(t *testing.T, picked ...resume.Session) {
	t.Helper()
	prev := pickSessionsFn
	pickSessionsFn = func([]resume.Session, theme.Theme, string) ([]resume.Session, error) { return picked, nil }
	t.Cleanup(func() { pickSessionsFn = prev })
}

// TestResumeBatch_OpensOneTabEach is forgectl#1533: the picked sessions each
// open in their own folder, and only the first takes focus.
func TestResumeBatch_OpensOneTabEach(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)
	pinScan(t, s...)
	pinPickMany(t, s...)
	pinTTY(t, true)

	cmd, out, errOut := newTestCmd()
	if err := runResume(cmd, deps, nil, 0, resumeFlags{keepMode: true}); err != nil {
		t.Fatalf("err = %v, stderr %q", err, errOut.String())
	}
	if len(*tabs) != 3 {
		t.Fatalf("%d tabs opened, want 3", len(*tabs))
	}
	for i, c := range *tabs {
		want := []string{testForgectl, "resume", "--keep-permission-mode", s[i].ID}
		if c.Folder != s[i].Cwd || c.Name != s[i].Name || c.Space != "sp2" || !reflect.DeepEqual(c.Argv, want) {
			t.Errorf("tab %d = %+v", i, c)
		}
		if c.Focus == nil || *c.Focus != (i == 0) {
			t.Errorf("tab %d focus = %v, want %v sent explicitly", i, c.Focus, i == 0)
		}
		if !strings.Contains(out.String(), s[i].ID) {
			t.Errorf("stdout does not report %s: %q", s[i].ID, out.String())
		}
	}
}

// TestResumeBatch_Filters: filters that each name one session need no picker,
// a session named twice opens once, and a miss resumes nothing.
func TestResumeBatch_Filters(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)
	pinScanByID(t, s)
	calls := pinPick(t, explodingPick)
	pinTTY(t, true)

	cmd, _, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"work-a", s[2].ID, "aaaaaaaa"}, 0, resumeFlags{}); err != nil {
		t.Fatal(err)
	}
	if len(*tabs) != 2 || *calls != 0 {
		t.Fatalf("%d tabs, %d picks; want 2 and 0", len(*tabs), *calls)
	}

	*tabs = nil
	err := runResume(cmd, deps, []string{"work-a", "nope"}, 0, resumeFlags{})
	if ExitCode(err) != 1 || !strings.Contains(err.Error(), `"nope"`) || len(*tabs) != 0 {
		t.Errorf("err = %v, %d tabs; want exit 1 naming the miss and no tab", err, len(*tabs))
	}

	pinTTY(t, false)
	cmd, out, _ := newTestCmd()
	err = runResume(cmd, deps, []string{"work-a", "work"}, 0, resumeFlags{})
	if len(*tabs) != 0 {
		t.Errorf("an ambiguous filter opened %d tabs", len(*tabs))
	}
	assertCandidateList(t, out.String(), err, s)
}

// TestResumeBatch_HerdrFlagTakesOne: --herdr opens a tab for a single session,
// and the flags the tab's resume needs travel with it.
func TestResumeBatch_HerdrFlagTakesOne(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)[0]
	s.Live, s.Pid = true, 42
	pinScan(t, s)
	pinTTY(t, false)
	t.Setenv(noDangerEnv, "1")

	cmd, _, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true, fork: true}); err != nil {
		t.Fatal(err)
	}
	want := []string{testForgectl, "resume", "--fork", "--no-danger", s.ID}
	if len(*tabs) != 1 || !reflect.DeepEqual((*tabs)[0].Argv, want) {
		t.Errorf("tabs = %+v, want one running %v", *tabs, want)
	}
}

// TestResumeBatch_OneRefusalOpensNothing: a running session refuses the whole
// batch before any tab opens, with the code a single resume gives.
func TestResumeBatch_OneRefusalOpensNothing(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		deps, tabs := fakeHerdrApp(t, localLS, 0)
		s := batchSessions(t)
		s[1].Live, s[1].Pid = true, 4242
		s[2].Cwd = "/nonexistent/folder"
		pinScanByID(t, s)
		cmd, _, errOut := newTestCmd()
		err := runResume(cmd, deps, []string{"work-a", "work-b", "work-c"}, 0, resumeFlags{dryRun: dryRun})
		if ExitCode(err) != 2 || len(*tabs) != 0 {
			t.Errorf("dryRun=%v: err = %v (exit %d), %d tabs; want exit 2 and none", dryRun, err, ExitCode(err), len(*tabs))
		}
		if e := errOut.String(); !strings.Contains(e, "4242") || !strings.Contains(e, "/nonexistent/folder") {
			t.Errorf("dryRun=%v: stderr must name both refusals, got %q", dryRun, e)
		}
	}
}

func TestResumeBatch_DryRunOpensNothing(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)
	pinScanByID(t, s)
	cmd, out, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"work-a", "work-b"}, 0, resumeFlags{dryRun: true}); err != nil {
		t.Fatal(err)
	}
	if len(*tabs) != 0 {
		t.Errorf("--dry-run opened %d tabs", len(*tabs))
	}
	for _, x := range s[:2] {
		if want := "tab     " + testForgectl + " resume " + x.ID; !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
		}
	}
}

// TestResumeBatch_AFailedTabDoesNotStopTheRest: the next tab takes the focus
// the failed first one did not, and the failure names the command to run.
func TestResumeBatch_AFailedTabDoesNotStopTheRest(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 1)
	s := batchSessions(t)
	pinScanByID(t, s)
	cmd, _, errOut := newTestCmd()
	err := runResume(cmd, deps, []string{"work-a", "work-b", "work-c"}, 0, resumeFlags{keepMode: true})
	if ExitCode(err) != 1 || !strings.Contains(err.Error(), "opened 2 of 3") {
		t.Errorf("err = %v", err)
	}
	if len(*tabs) != 3 || !*(*tabs)[1].Focus || *(*tabs)[2].Focus {
		t.Errorf("tabs = %+v; want the second focused and the third not", *tabs)
	}
	if want := "forgectl resume --keep-permission-mode " + s[0].ID; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr lacks %q: %q", want, errOut.String())
	}
}

func TestResumeBatch_RemoteSpaceRefused(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, `{"spaces":[{"id":"sp1","active":true,"machine":"box","tabs":[]}]}`, 0)
	pinScan(t, batchSessions(t)[0])
	cmd, _, _ := newTestCmd()
	err := runResume(cmd, deps, []string{"a"}, 0, resumeFlags{herdr: true})
	if ExitCode(err) != 1 || !strings.Contains(err.Error(), "another machine") || len(*tabs) != 0 {
		t.Errorf("err = %v, %d tabs", err, len(*tabs))
	}
}

// TestResumeBatch_PromptRefused: a first prompt never reaches a batch or a tab.
func TestResumeBatch_PromptRefused(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)
	pinScan(t, s...)
	pinPickMany(t, s[:2]...)
	pinTTY(t, true)
	for name, flags := range map[string]resumeFlags{
		"--herdr":    {herdr: true, prompt: "hi"},
		"two picked": {prompt: "hi"},
	} {
		cmd, _, _ := newTestCmd()
		if err := runResume(cmd, deps, []string{"cc"}, 0, flags); ExitCode(err) != 2 || len(*tabs) != 0 {
			t.Errorf("%s: err = %v, %d tabs; want exit 2 and none", name, err, len(*tabs))
		}
	}
}

// TestResumeBatch_WholeIDIsExact: a filter also matches folders, and another
// session's folder can hold this one's id.
func TestResumeBatch_WholeIDIsExact(t *testing.T) {
	s := batchSessions(t)
	s[1].Name = "in " + s[0].ID
	pinScanByID(t, s)
	m, err := matchSessions([]string{s[0].ID}, 0)
	if err != nil || m.ambiguous || len(m.sessions) != 1 || m.sessions[0].ID != s[0].ID {
		t.Errorf("matches = %+v, %v; want only the session with that id", m, err)
	}
}

// TestResumeBatch_RelativeFolderRefusedUpFront: a relative folder can exist
// under this directory, but no tab can open in it.
func TestResumeBatch_RelativeFolderRefusedUpFront(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)
	s[1].Cwd = "."
	pinScanByID(t, s)
	cmd, _, _ := newTestCmd()
	err := runResume(cmd, deps, []string{"work-a", "work-b"}, 0, resumeFlags{})
	if ExitCode(err) != 1 || len(*tabs) != 0 {
		t.Errorf("err = %v, %d tabs; want exit 1 and none", err, len(*tabs))
	}
}

// TestResumeBatch_CarriesTheConfigFolders: a tab must read the sessions and the
// launch posture this run checked.
func TestResumeBatch_CarriesTheConfigFolders(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)[0]
	pinScan(t, s)
	t.Setenv("CLAUDE_CONFIG_DIR", "/alt/claude")
	t.Setenv("XDG_CONFIG_HOME", "/alt/xdg")
	cmd, _, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true}); err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/bin/env", "CLAUDE_CONFIG_DIR=/alt/claude", "XDG_CONFIG_HOME=/alt/xdg", testForgectl, "resume", s.ID}
	if len(*tabs) != 1 || !reflect.DeepEqual((*tabs)[0].Argv, want) {
		t.Errorf("tabs = %+v, want argv %v", *tabs, want)
	}
}

// TestResumeBatch_CarriesTheClaudeBinary: the tab must run the claude this run
// checked, named so it resolves the same from the tab's folder.
func TestResumeBatch_CarriesTheClaudeBinary(t *testing.T) {
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	s := batchSessions(t)[0]
	pinScan(t, s)
	dir := t.TempDir()
	writeFakeClaude(t, filepath.Join(dir, "claude"), "")
	t.Chdir(dir)
	want, err := filepath.Abs("claude")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(envClaudeBin, "./claude")
	cmd, _, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true}); err != nil {
		t.Fatal(err)
	}
	if len(*tabs) != 1 || !reflect.DeepEqual((*tabs)[0].Argv, []string{"/usr/bin/env", envClaudeBin + "=" + want, testForgectl, "resume", s.ID}) {
		t.Errorf("tabs = %+v, want %s=%s carried", *tabs, envClaudeBin, want)
	}
}

// TestResumeBatch_PrintedCommandPastes: the by-hand command and the dry run's
// tab line are shell words, whatever the paths hold, and a long path is whole.
func TestResumeBatch_PrintedCommandPastes(t *testing.T) {
	long := "/home/a b/$(touch x);c/" + strings.Repeat("d", 2*termsafe.PathEchoMaxRunes)
	for _, dryRun := range []bool{false, true} {
		deps, _ := fakeHerdrApp(t, localLS, 1)
		tabForgectl = func() (string, error) { return "/opt/my bin/forgectl", nil }
		s := batchSessions(t)[0]
		pinScan(t, s)
		t.Setenv("CLAUDE_CONFIG_DIR", long)
		cmd, out, errOut := newTestCmd()
		err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true, dryRun: dryRun})
		if (err == nil) != dryRun {
			t.Fatalf("dryRun=%v: err = %v", dryRun, err)
		}
		want := "/usr/bin/env 'CLAUDE_CONFIG_DIR=" + long + "' '/opt/my bin/forgectl' resume " + s.ID + "\n"
		if got := out.String() + errOut.String(); !strings.Contains(got, want) {
			t.Errorf("dryRun=%v: output lacks %q:\n%s", dryRun, want, got)
		}
	}
}

// TestResumeBatch_DryRunNamesAllowDanger: a tab is a terminal, so allow_danger
// applies there although a piped run in place withholds it. The dry run says so
// only when it does.
func TestResumeBatch_DryRunNamesAllowDanger(t *testing.T) {
	for _, tc := range []struct {
		name            string
		allow, noDanger bool
		env             string
		want            bool
	}{
		{name: "on", allow: true, want: true},
		{name: "off", allow: false},
		{name: "--no-danger", allow: true, noDanger: true},
		{name: "variable", allow: true, env: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _ := fakeHerdrApp(t, localLS, 0)
			deps.Cfg.Launch.Defaults.AllowDanger = &tc.allow
			t.Setenv(noDangerEnv, tc.env)
			pinScan(t, batchSessions(t)[0])
			cmd, out, _ := newTestCmd()
			if err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true, dryRun: true, noDanger: tc.noDanger}); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(out.String(), "allow_danger applies"); got != tc.want {
				t.Errorf("names allow_danger = %v, want %v:\n%s", got, tc.want, out.String())
			}
		})
	}
}

// TestResumeBatch_SkipsCommandsProbeAndReportsOpenTabError verifies openInHerdr
// queries herdr-app ls directly without spawning `herdr-app commands` first,
// letting OpenTab surface any tab.new error directly.
func TestResumeBatch_SkipsCommandsProbeAndReportsOpenTabError(t *testing.T) {
	deps, _ := fakeHerdrApp(t, localLS, 1)
	fake := deps.Runner.(*exec.FakeRunner)
	s := batchSessions(t)[0]
	pinScan(t, s)

	cmd, _, _ := newTestCmd()
	if err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true, dryRun: true}); err != nil {
		t.Fatalf("dry-run err = %v", err)
	}
	if len(fake.Calls) != 1 || fake.Calls[0].Name != "herdr-app" || strings.Join(fake.Calls[0].Args, " ") != "ls" {
		t.Fatalf("dry-run calls = %+v, want only `herdr-app ls`", fake.Calls)
	}

	fake.Calls = nil
	cmd, _, errOut := newTestCmd()
	err := runResume(cmd, deps, []string{"x"}, 0, resumeFlags{herdr: true})
	if ExitCode(err) != 1 || !strings.Contains(errOut.String(), "could not open a tab") {
		t.Fatalf("err = %v, stderr = %q; want exit 1 reporting OpenTab error", err, errOut.String())
	}
	if len(fake.Calls) != 2 || fake.Calls[0].Args[0] != "ls" || fake.Calls[1].Args[0] != "do" {
		t.Fatalf("live calls = %+v, want [ls, do tab.new] without `commands`", fake.Calls)
	}
}
