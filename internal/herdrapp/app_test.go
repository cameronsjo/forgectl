// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdrapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // test fixture
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return strings.TrimRight(string(raw), "\r\n")
}

func runnerFor(out string, err error) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return out, err }}
}

// appRunner answers `herdr-app ls` and `commands` from the recorded fixtures
// and records every other call.
func appRunner(t *testing.T, doErr error, doOut string) *exec.FakeRunner {
	t.Helper()
	lsOut := fixture(t, "herdr_app_ls.json")
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		switch {
		case name == AppBinary && len(args) == 1 && args[0] == "ls":
			return lsOut, nil
		case name == AppBinary && len(args) > 0 && args[0] == "do":
			return doOut, doErr
		case name == AppBinary && len(args) == 1 && args[0] == "commands":
			return fixture(t, "herdr_app_commands.json"), nil
		}
		t.Errorf("unexpected call %s %v", name, args)
		return "", nil
	}}
}

func TestAppWorkspacesMapsSpaces(t *testing.T) {
	got, err := NewApp(appRunner(t, nil, "")).Workspaces(context.Background())
	if err != nil {
		t.Fatalf("Workspaces: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1: %+v", len(got), got)
	}
	w := got[0]
	if w.WorkspaceID != "sp8a41fc22e40d665646f4384830f2ff26" || w.Label != "Space 1" || w.Number != 1 || !w.Focused {
		t.Errorf("workspace = %+v", w)
	}
	if w.TabCount != 8 || w.ActiveTabID != "tb23e19309cbf2a46a2b1661ddc4854c32" {
		t.Errorf("tabs = %d active = %q", w.TabCount, w.ActiveTabID)
	}
	if w.PaneCount != 10 {
		t.Errorf("PaneCount = %d, want 10", w.PaneCount)
	}
}

func TestAppReadsFailClosed(t *testing.T) {
	for name, out := range map[string]string{"not json": "nope", "no spaces key": `{"windows":[]}`} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewApp(runnerFor(out, nil)).Workspaces(context.Background()); err == nil {
				t.Error("want an error, got nil: a malformed ls must not read as an empty window")
			}
		})
	}
	boom := errors.New("no window")
	if _, err := NewApp(runnerFor("", boom)).Workspaces(context.Background()); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the runner's error wrapped", err)
	}
}

func TestAppDoReportsRefusals(t *testing.T) {
	ctx := context.Background()
	// Exit 0 with an error object is a refusal, not a success.
	if err := NewApp(appRunner(t, nil, `{"error":{"message":"no such pane"}}`)).ClosePane(ctx, "p1"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("err = %v, want a refusal", err)
	}
	boom := errors.New("exit 1")
	if err := NewApp(appRunner(t, boom, "")).ClosePane(ctx, "p1"); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the runner's error", err)
	}
	// Bad operands never reach the runner.
	r := &exec.FakeRunner{}
	c := NewApp(r)
	if err := c.ClosePane(ctx, "--help"); err == nil {
		t.Error("a flag-like id must be refused")
	}
	if len(r.Calls) != 0 {
		t.Errorf("calls = %+v, want none", r.Calls)
	}
}

func TestSpaceLabels(t *testing.T) {
	spaces := []appSpace{
		{ID: "a", Name: "named", Folder: "/x/proj"},
		{ID: "b", Folder: "/x/proj"},
		{ID: "c", Folder: "/y/proj"},
		{ID: "d", Folder: "/x/solo"},
		{ID: "e"},
		{ID: "f"},
		{ID: "g", Folder: "/"},
	}
	want := []string{"named", "proj 2", "proj 3", "solo", "space 5", "space 6", "space 7"}
	if got := spaceLabels(spaces); !reflect.DeepEqual(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

func TestAppCommands(t *testing.T) {
	names, err := AppCommands(context.Background(), appRunner(t, nil, ""), AppBinary)
	if err != nil || len(names) == 0 {
		t.Errorf("recorded command list should decode: %v, %v", names, err)
	}
	if _, err := AppCommands(context.Background(), runnerFor("garbage", nil), AppBinary); err == nil {
		t.Error("a non-JSON list must fail")
	}
	boom := errors.New("missing")
	if _, err := AppCommands(context.Background(), runnerFor("", boom), AppBinary); !errors.Is(err, boom) {
		t.Errorf("err = %v, want runner error wrapped", err)
	}
}

func TestAppLocateTerminalReadsLsOnly(t *testing.T) {
	r := &exec.FakeRunner{RunFunc: func(name string, _ []string) (string, error) {
		if name == AppBinary {
			return fixture(t, "herdr_app_ls.json"), nil
		}
		return "", errors.New("unexpected " + name)
	}}
	app := NewApp(r)
	space, tab, err := app.LocateTerminal(context.Background(), "t57")
	if err != nil {
		t.Fatalf("LocateTerminal: %v", err)
	}
	if space != "sp8a41fc22e40d665646f4384830f2ff26" || tab != "tba657915f02a55fb24163fc81d37f579b" {
		t.Errorf("located %s / %s, want tab-2 of Space 1", space, tab)
	}
	if len(r.Calls) != 1 || r.Calls[0].Name != AppBinary {
		t.Errorf("calls %+v, want one ls through %s", r.Calls, AppBinary)
	}
	if _, _, err := app.LocateTerminal(context.Background(), "t-none"); err == nil || !strings.Contains(err.Error(), "t-none") {
		t.Errorf("unknown terminal: err = %v, want one naming it", err)
	}
}

func TestAppTerminalPaneAndClosePane(t *testing.T) {
	r := appRunner(t, nil, "{}")
	app, ctx := NewApp(r), context.Background()
	if pane, agents, err := app.TerminalPane(ctx, "t4y"); err != nil || pane != "p47ca8bfc67e5cadbb2a51f27df3c26d7" || agents != 1 {
		t.Errorf("t4y = %q, %d, %v", pane, agents, err)
	}
	if pane, agents, err := app.TerminalPane(ctx, "t-none"); err != nil || pane != "" || agents != 0 {
		t.Errorf("unknown terminal = %q, %d, %v", pane, agents, err)
	}
	if err := app.ClosePane(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"do", "pane.close", `{"pane":"p1"}`}
	if got := r.Calls[len(r.Calls)-1].Args; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
	n := len(r.Calls)
	if err := app.ClosePane(ctx, ""); err == nil || len(r.Calls) != n {
		t.Error("an empty pane id reached herdr-app, which would close the focused pane")
	}
}

func TestAppOpenTab(t *testing.T) {
	r := appRunner(t, nil, `{"tab":"tb9"}`)
	app := NewApp(r)
	ctx := context.Background()
	space, err := app.LocalSpace(ctx)
	if err != nil || space != "sp8a41fc22e40d665646f4384830f2ff26" {
		t.Fatalf("LocalSpace = %q, %v", space, err)
	}
	if err := CheckOpenTab(ctx, r); err != nil {
		t.Fatalf("CheckOpenTab: %v", err)
	}
	err = app.OpenTab(ctx, NewTab{Name: "n", Space: "sp1", Folder: "/w/a b", Argv: []string{"/bin/x", "a; b"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"do", "tab.new", `{"argv":["/bin/x","a; b"],"focus":false,"folder":"/w/a b","name":"n","space":"sp1"}`}
	if got := r.Calls[len(r.Calls)-1].Args; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}

	n := len(r.Calls)
	for name, bad := range map[string]NewTab{
		"relative folder":  {Folder: "w", Argv: []string{"/bin/x"}},
		"non-UTF-8 folder": {Folder: "/w\xff", Argv: []string{"/bin/x"}},
		"no argv":          {Folder: "/w"},
		"relative program": {Folder: "/w", Argv: []string{"x"}},
		"flag as space":    {Folder: "/w", Argv: []string{"/bin/x"}, Space: "--help"},
	} {
		if app.OpenTab(ctx, bad) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(r.Calls) != n {
		t.Error("a refused tab still reached herdr-app")
	}
}

// herdr-app exits 1 with its reason on stdout, which a runner error's own text
// leaves out.
func TestAppOpenTabReportsTheReason(t *testing.T) {
	failed := &exec.CommandError{Name: AppBinary, ExitCode: 1, Output: `{"error":"no space \"sp1\""}`}
	err := NewApp(appRunner(t, failed, "")).OpenTab(context.Background(), NewTab{Folder: "/w", Argv: []string{"/bin/x"}})
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Errorf("err = %v", err)
	}
}
