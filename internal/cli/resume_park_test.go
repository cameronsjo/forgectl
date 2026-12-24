// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
)

const (
	parkSID  = "aaaaaaaa-0000-4000-8000-000000000000"
	parkSID2 = "bbbbbbbb-0000-4000-8000-000000000000"
)

func writeParkFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// addTranscript gives a session one turn and returns its new folder.
func addTranscript(t *testing.T, p resume.Paths, id string) string {
	t.Helper()
	cwd := t.TempDir()
	writeParkFile(t, filepath.Join(p.ClaudeHome, "projects", claudeproject.Slug(cwd), id+".jsonl"), `{"type":"user"}`+"\n")
	return cwd
}

// registerLive makes this test process the session's claude.
func registerLive(t *testing.T, p resume.Paths, id, cwd string) {
	t.Helper()
	pid := itoaCLI(os.Getpid())
	writeParkFile(t, filepath.Join(p.ClaudeHome, "sessions", pid+".json"),
		`{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"`+cwd+`","name":"mine","status":"idle","procStart":"`+restartProcStart+`"}`)
}

// cliParkEnv is a claude the checks pass, whose stop is only counted.
type cliParkEnv struct {
	cliRestartEnv
	closed int
}

func (f *cliParkEnv) ReadEntry(pid int) (resume.RegistryEntry, bool) {
	e, ok := f.cliRestartEnv.ReadEntry(pid)
	e.SessionID = parkSID
	return e, ok
}
func (f *cliParkEnv) Capture(string) error       { return nil }
func (f *cliParkEnv) IsWorker(int) (bool, error) { return false, nil }
func (f *cliParkEnv) Locate(context.Context, resume.OutdatedSession) (resume.ParkHost, string, error) {
	return cliParkHost{f}, "t7", nil
}

type cliParkHost struct{ f *cliParkEnv }

func (h cliParkHost) Pane(ctx context.Context, p string) (resume.PaneState, error) {
	st, err := h.f.Pane(ctx, p)
	st.NoLabel = true
	return st, err
}
func (h cliParkHost) Screen(ctx context.Context, p string) (string, error) { return h.f.Screen(ctx, p) }
func (h cliParkHost) Close(context.Context, string, int) error             { h.f.closed++; return nil }

func pinPark(t *testing.T, env *cliParkEnv) {
	t.Helper()
	env.pid = os.Getpid()
	prev := parkOverride
	parkOverride = func(r *resume.ParkRequest) { r.Env, r.HandleSignals = env, false }
	t.Cleanup(func() { parkOverride = prev })
}

func runResumeSub(t *testing.T, deps module.Deps, args ...string) (string, error) {
	t.Helper()
	cmd := newResumeCmd(deps)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestResumePark_Usage(t *testing.T) {
	env := &cliParkEnv{}
	pinPark(t, env)
	p := pinResumePaths(t)
	registerLive(t, p, parkSID, addTranscript(t, p, parkSID))
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no selector":     {[]string{"park"}, 2},
		"empty filter":    {[]string{"park", ""}, 2},
		"zero idle":       {[]string{"park", "--idle", "0s", "x"}, 2},
		"no match":        {[]string{"park", "zzz"}, 1},
		"unpark neither":  {[]string{"unpark"}, 2},
		"unpark both":     {[]string{"unpark", "--all", "x"}, 2},
		"unpark empty":    {[]string{"unpark", ""}, 2},
		"unpark no match": {[]string{"unpark", "zzz"}, 1},
	} {
		if out, err := runResumeSub(t, module.Deps{}, tc.args...); ExitCode(err) != tc.code {
			t.Errorf("%s: exit %d (%v), want %d\n%s", name, ExitCode(err), err, tc.code, out)
		}
	}
	if env.terminated != 0 {
		t.Fatal("a refused run stopped a session")
	}
}

func TestResumePark_ParksAndLists(t *testing.T) {
	deps, _ := fakeHerdrApp(t, localLS, 0)
	p := pinResumePaths(t)
	env := &cliParkEnv{}
	pinPark(t, env)
	registerLive(t, p, parkSID, addTranscript(t, p, parkSID))

	out, err := runResumeSub(t, deps, "park", parkSID, "--dry-run")
	if err != nil || !strings.HasPrefix(out, "park ") || env.terminated != 0 {
		t.Fatalf("dry run: %v, terminated %d\n%s", err, env.terminated, out)
	}
	out, err = runResumeSub(t, deps, "park", parkSID)
	if err != nil || env.terminated != 1 || env.closed != 1 || !strings.Contains(out, "parked") {
		t.Fatalf("park: %v, terminated %d, closed %d\n%s", err, env.terminated, env.closed, out)
	}
	// The process is this test, so its exit is its registry file going away.
	if err := os.RemoveAll(filepath.Join(p.ClaudeHome, "sessions")); err != nil {
		t.Fatal(err)
	}
	out, err = runResumeSub(t, deps, "ls")
	if err != nil || !strings.Contains(out, "(parked)") {
		t.Fatalf("ls: %v\n%s", err, out)
	}
	out, err = runResumeSub(t, deps, "ls", "--parked", "--json", "--limit", "1")
	if err != nil || !strings.Contains(out, `"parked_at"`) || !strings.Contains(out, parkSID) {
		t.Fatalf("ls --parked --json: %v\n%s", err, out)
	}
}

// TestResumePark_SkipExitCode: a skip fails a run that named the session, and
// not one that swept by --idle.
func TestResumePark_SkipExitCode(t *testing.T) {
	deps, _ := fakeHerdrApp(t, localLS, 0)
	p := pinResumePaths(t)
	env := &cliParkEnv{}
	env.status = "busy"
	pinPark(t, env)
	cwd := addTranscript(t, p, parkSID)
	registerLive(t, p, parkSID, cwd)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(p.ClaudeHome, "projects", claudeproject.Slug(cwd), parkSID+".jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	if out, err := runResumeSub(t, deps, "park", parkSID); ExitCode(err) != 1 || !strings.Contains(out, "skipped") {
		t.Errorf("named: exit %d\n%s", ExitCode(err), out)
	}
	if out, err := runResumeSub(t, deps, "park", "--idle", "10m"); err != nil || !strings.Contains(out, "skipped") {
		t.Errorf("--idle: %v\n%s", err, out)
	}
	if env.terminated != 0 {
		t.Error("a busy session was stopped")
	}
}

func TestResumeUnpark(t *testing.T) {
	prev := unparkWait
	unparkWait = time.Millisecond
	t.Cleanup(func() { unparkWait = prev })
	deps, tabs := fakeHerdrApp(t, localLS, 0)
	p := pinResumePaths(t)
	cwd := addTranscript(t, p, parkSID)
	gone := filepath.Join(t.TempDir(), "gone")
	for id, dir := range map[string]string{parkSID: cwd, parkSID2: gone} {
		if err := resume.MarkParked(p.StoreDir, resume.ParkedMark{ID: id, Cwd: dir, ParkedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	out, err := runResumeSub(t, deps, "unpark", parkSID, "--dry-run")
	if err != nil || len(*tabs) != 0 || !strings.Contains(out, parkSID) {
		t.Fatalf("dry run: %v, %d tabs\n%s", err, len(*tabs), out)
	}

	// Claude never registers, so the session must stay on the list.
	out, err = runResumeSub(t, deps, "unpark", parkSID)
	if ExitCode(err) != 1 || len(*tabs) != 1 || !strings.Contains(out, "still listed as parked") {
		t.Fatalf("exit %d, %d tabs\n%s", ExitCode(err), len(*tabs), out)
	}
	if got := (*tabs)[0]; got.Folder != cwd || strings.Join(got.Argv, " ") != testForgectl+" resume --keep-permission-mode "+parkSID {
		t.Errorf("tab = %+v", got)
	}
	if len(resume.LoadParked(p.StoreDir)) != 2 {
		t.Fatal("a session that did not start left the parked list")
	}

	// One folder is gone: the other still opens, and leaves the list once live.
	*tabs = nil
	fake := deps.Runner.(*exec.FakeRunner)
	answer := fake.RunFunc
	fake.RunFunc = func(name string, args []string) (string, error) {
		if len(args) > 1 && args[1] == "tab.new" {
			registerLive(t, p, parkSID, cwd)
		}
		return answer(name, args)
	}
	out, err = runResumeSub(t, deps, "unpark", "--all")
	if ExitCode(err) != 1 || len(*tabs) != 1 || !strings.Contains(out, "stays parked") {
		t.Fatalf("exit %d, %d tabs\n%s", ExitCode(err), len(*tabs), out)
	}
	left := resume.LoadParked(p.StoreDir)
	if _, ok := left[parkSID2]; !ok || len(left) != 1 {
		t.Fatalf("parked = %v, want only the one that could not resume", left)
	}
}

func TestResumeLs_ParkedFilterMatchesNone(t *testing.T) {
	p := pinResumePaths(t)
	cwd := addTranscript(t, p, parkSID)
	if out, err := runResumeSub(t, module.Deps{}, "ls", "--parked"); err != nil || out != "no parked sessions\n" {
		t.Errorf("nothing parked: %v, %q", err, out)
	}
	if err := resume.MarkParked(p.StoreDir, resume.ParkedMark{ID: parkSID, Cwd: cwd, ParkedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if out, err := runResumeSub(t, module.Deps{}, "ls", "--parked", "zzz"); err != nil || out != "no parked session matched \"zzz\"\n" {
		t.Errorf("filter matches none: %v, %q", err, out)
	}
}

// TestResumeUnpark_NotesDanger: the parked mark does not say whether the
// session ran with --no-danger, so a tab that gets the flag is named.
func TestResumeUnpark_NotesDanger(t *testing.T) {
	prev := unparkWait
	unparkWait = time.Millisecond
	t.Cleanup(func() { unparkWait = prev })
	for name, tc := range map[string]struct {
		allow bool
		env   string
		args  []string
		want  bool
	}{
		"allow_danger": {allow: true, want: true},
		"off":          {},
		"--no-danger":  {allow: true, args: []string{"--no-danger"}},
		"variable":     {allow: true, env: "1"},
	} {
		t.Run(name, func(t *testing.T) {
			deps, tabs := fakeHerdrApp(t, localLS, 0)
			deps.Cfg.Launch.Defaults.AllowDanger = &tc.allow
			t.Setenv(noDangerEnv, tc.env)
			p := pinResumePaths(t)
			if err := resume.MarkParked(p.StoreDir, resume.ParkedMark{ID: parkSID, Cwd: addTranscript(t, p, parkSID), ParkedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			out, _ := runResumeSub(t, deps, append([]string{"unpark", parkSID}, tc.args...)...)
			if got := strings.Contains(out, "does not record whether it ran with --no-danger"); got != tc.want || len(*tabs) != 1 {
				t.Errorf("note = %v, want %v; %d tabs\n%s", got, tc.want, len(*tabs), out)
			}
		})
	}
}
