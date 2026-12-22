// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume/restore"
	"github.com/cameronsjo/forgectl/internal/surface/herdrapp"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const (
	restoreSidA = "9cd66dc7-1670-48ec-ad0f-f48726c49ea8"
	restoreSidB = "a17d47f8-3381-4cc8-b9df-021692acb674"
)

type restoreFakeWindow struct{ calls []string }

func (w *restoreFakeWindow) Layout(context.Context) (herdrapp.Layout, error) {
	return herdrapp.Layout{}, nil
}

func (w *restoreFakeWindow) NewSpace(_ context.Context, name, _, _ string, _ []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "space.new "+name)
	return herdrapp.Placed{Space: "sp1", Tab: "tb1", Terminal: "t99"}, nil
}

func (w *restoreFakeWindow) NewTab(_ context.Context, _, name, _ string, _ []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "tab.new "+name)
	return herdrapp.Placed{Space: "sp1", Tab: "tb2", Terminal: "t98"}, nil
}

func (w *restoreFakeWindow) Split(context.Context, string, []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "pane.split")
	return herdrapp.Placed{Terminal: "t97"}, nil
}

type restoreFakeCore struct{ marks []string }

func (c *restoreFakeCore) Get(_ context.Context, addr string) (restore.Terminal, error) {
	return restore.Terminal{Address: addr, State: "live", Foreground: []string{"/opt/bin/codex"}}, nil
}

func (c *restoreFakeCore) Mark(_ context.Context, addr string, id restore.Identity) error {
	c.marks = append(c.marks, addr+"="+id.State)
	return nil
}

// restoreFixture is a fake environment with one fresh and one stale killed
// Codex session, both in a real directory under the allowed root.
func restoreFixture(t *testing.T) (restoreEnv, *restoreFakeWindow, *restoreFakeCore) {
	t.Helper()
	root := t.TempDir()
	cwd := filepath.Join(root, "repo")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	term := func(addr, sid string, ago time.Duration) restore.Terminal {
		return restore.Terminal{Address: addr, State: "finished", Reason: "killed", Cwd: cwd, FinishedMS: now.Add(-ago).UnixMilli(),
			Labels: map[string]string{"agent.kind": "codex", "agent.session": sid, "where": "Projects / drift", "herdr.tab": "tbold"}}
	}
	w, c := &restoreFakeWindow{}, &restoreFakeCore{}
	env := restoreEnv{
		Collect: func(context.Context) ([]restore.Terminal, error) {
			return []restore.Terminal{term("t1", restoreSidA, time.Hour), term("t2", restoreSidB, 30*time.Hour)}, nil
		},
		Window: w, Core: c,
		Launch: func(kind, session, cwd string) (restore.Launch, error) {
			return restore.Launch{Argv: []string{"/opt/bin/codex", "resume", session}, Cwd: cwd, Mode: "default"}, nil
		},
		Roots: []string{root}, Dir: t.TempDir(), Now: func() time.Time { return now },
		Sleep: func(context.Context, time.Duration) error { return nil },
		Pick: func([]restore.Row, theme.Theme) ([]restore.Row, string, error) {
			t.Error("the picker opened")
			return nil, "", errors.New("no picker in tests")
		},
		Actor: "operator", Machine: "test",
	}
	return env, w, c
}

func runRestoreCmd(t *testing.T, env restoreEnv, args ...string) (string, error) {
	t.Helper()
	old := restoreEnvFn
	restoreEnvFn = func(module.Deps) (restoreEnv, error) { return env, nil }
	t.Cleanup(func() { restoreEnvFn = old })
	cmd := newResumeRestoreCmd(module.Deps{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestResumeRestoreDryRunStartsNothing(t *testing.T) {
	env, w, c := restoreFixture(t)
	out, err := runRestoreCmd(t, env, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.calls)+len(c.marks) != 0 {
		t.Errorf("dry run acted: %v %v", w.calls, c.marks)
	}
	for _, want := range []string{"Projects / drift", "[x]  codex  " + restoreSidA, "[ ]  codex  " + restoreSidB, "argv /opt/bin/codex resume " + restoreSidA} {
		if !strings.Contains(out, want) {
			t.Errorf("plan missing %q:\n%s", want, out)
		}
	}
}

func TestResumeRestoreJSONNeverAppliesWithoutYes(t *testing.T) {
	env, w, _ := restoreFixture(t)
	out, err := runRestoreCmd(t, env, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.calls) != 0 {
		t.Errorf("--json without --yes launched %v", w.calls)
	}
	if !strings.Contains(out, `"rows"`) || !strings.Contains(out, restoreSidA) {
		t.Errorf("no JSON plan: %s", out)
	}
}

func TestResumeRestoreWithoutTerminalNeedsYes(t *testing.T) {
	env, w, _ := restoreFixture(t)
	old := isInteractiveTTY
	isInteractiveTTY = func() bool { return false }
	t.Cleanup(func() { isInteractiveTTY = old })
	out, err := runRestoreCmd(t, env)
	if err != nil || len(w.calls) != 0 || !strings.Contains(out, "pass --yes") {
		t.Errorf("err %v calls %v out %s", err, w.calls, out)
	}
}

func TestResumeRestoreYesAppliesTheFreshRowAndAudits(t *testing.T) {
	env, w, c := restoreFixture(t)
	out, err := runRestoreCmd(t, env, "--yes")
	if err != nil {
		t.Fatalf("err %v\n%s", err, out)
	}
	if strings.Join(w.calls, "|") != "space.new Projects" {
		t.Errorf("calls = %v, want only the fresh session opened", w.calls)
	}
	if strings.Join(c.marks, "|") != "t99=|t1=restored" {
		t.Errorf("marks = %v", c.marks)
	}
	entries, err := restore.ReadAudit(env.Dir, 0)
	if err != nil || len(entries) != 1 || entries[0].Action != restore.ActionResumed || entries[0].Terminal != "t99" || entries[0].From != "t1" {
		t.Errorf("audit = %+v, %v", entries, err)
	}
}

// A run whose picker returns after another run restored the same session
// must start nothing for it: the plan is read again under the lock.
func TestResumeRestoreStalePickLaunchesNothing(t *testing.T) {
	env, w, c := restoreFixture(t)
	first := env.Collect
	calls := 0
	env.Collect = func(ctx context.Context) ([]restore.Terminal, error) {
		calls++
		terms, err := first(ctx)
		if calls == 1 || err != nil {
			return terms, err
		}
		// Meanwhile another run restored A: its old terminal is labelled
		// restored and a new one runs it.
		for i := range terms {
			if terms[i].Address == "t1" {
				terms[i].Labels["agent.state"] = "restored"
			}
		}
		return append(terms, restore.Terminal{Address: "t50", State: "live", Cwd: terms[0].Cwd,
			Foreground: []string{"/opt/bin/codex", "resume", restoreSidA}}), nil
	}
	env.Pick = func(rows []restore.Row, _ theme.Theme) ([]restore.Row, string, error) {
		for _, r := range rows {
			if r.Session == restoreSidA {
				return []restore.Row{r}, restoreChoiceRestore, nil
			}
		}
		t.Fatal("session A was not offered")
		return nil, "", nil
	}
	old := isInteractiveTTY
	isInteractiveTTY = func() bool { return true }
	t.Cleanup(func() { isInteractiveTTY = old })
	out, err := runRestoreCmd(t, env)
	if err != nil {
		t.Fatalf("err %v\n%s", err, out)
	}
	if len(w.calls)+len(c.marks) != 0 {
		t.Errorf("a stale pick acted: calls %v marks %v", w.calls, c.marks)
	}
	if calls != 2 || !strings.Contains(out, "skipped-live codex  "+restoreSidA) {
		t.Errorf("collects %d, out:\n%s", calls, out)
	}
}

func TestResumeRestoreJSONYesIsOneJSONValue(t *testing.T) {
	env, w, _ := restoreFixture(t)
	out, err := runRestoreCmd(t, env, "--json", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Rows    []json.RawMessage `json:"rows"`
		Results []struct {
			Action   string `json:"action"`
			Terminal string `json:"terminal"`
		} `json:"results"`
	}
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if dec.More() {
		t.Errorf("more than one JSON value on stdout:\n%s", out)
	}
	if len(w.calls) != 1 || len(doc.Rows) != 2 || len(doc.Results) != 1 || doc.Results[0].Action != restore.ActionResumed {
		t.Errorf("calls %v doc %+v", w.calls, doc)
	}
}

func TestResumeRestoreCheckFailsWhenAWriterIsNotWired(t *testing.T) {
	env, _, _ := restoreFixture(t)
	env.Collect = func(context.Context) ([]restore.Terminal, error) {
		return []restore.Terminal{{Address: "t5", State: "live", Foreground: []string{"/opt/bin/codex"}}}, nil
	}
	out, err := runRestoreCmd(t, env, "--check")
	if ExitCode(err) != exitFailed || !strings.Contains(out, "FAIL writer not wired: codex") {
		t.Errorf("exit %d out %s", ExitCode(err), out)
	}
}

func TestResumeRestoreNeedsHerdrAppAndHc(t *testing.T) {
	old := restoreLookPath
	restoreLookPath = func(name string) (string, error) {
		if name == "herdr-app" {
			return "", errors.New("not found")
		}
		return "/usr/local/bin/" + name, nil
	}
	t.Cleanup(func() { restoreLookPath = old })
	cmd := newResumeRestoreCmd(module.Deps{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--dry-run"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("err = %v, want exit 0", err)
	}
	if strings.TrimSpace(out.String()) != restoreNeedsText {
		t.Errorf("out = %q", out.String())
	}
}

func TestRestoreActor(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		tty  string
		want string
	}{
		{map[string]string{"CLAUDE_CODE_SESSION_ID": restoreSidA}, "", "agent:claude:" + restoreSidA},
		{map[string]string{"CODEX_THREAD_ID": restoreSidB}, "/dev/ttys001", "agent:codex:" + restoreSidB},
		{map[string]string{"CODEX_THREAD_ID": "not-a-uuid"}, "", "agent:codex"},
		{map[string]string{"PI_SESSION_ID": restoreSidA}, "", "agent:pi:" + restoreSidA},
		{map[string]string{"PI_CODING_AGENT": "true"}, "", "agent:pi"},
		{map[string]string{}, "/dev/ttys001", "operator:/dev/ttys001"},
		{map[string]string{}, "", "operator"},
	} {
		if got := restoreActorFrom(func(k string) string { return tc.env[k] }, tc.tty); got != tc.want {
			t.Errorf("env %v: actor %q, want %q", tc.env, got, tc.want)
		}
	}
}
