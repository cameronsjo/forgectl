// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/herdrapp"
)

type fakeWindow struct {
	layout herdrapp.Layout
	calls  []string
	next   int
	fail   map[string]bool // verb -> fail
	kinds  map[string]string
}

func (w *fakeWindow) place(verb, space, tab string, argv []string) (herdrapp.Placed, error) {
	if w.fail[verb] {
		return herdrapp.Placed{}, errors.New("herdr-app: the call failed")
	}
	w.next++
	term := fmt.Sprintf("t9%d", w.next)
	pane := fmt.Sprintf("p9%d", w.next)
	w.kinds[term] = strings.TrimPrefix(argv[0], "/bin/")
	switch verb {
	case "space.new":
		space, tab = fmt.Sprintf("sp9%d", w.next), fmt.Sprintf("tb9%d", w.next)
		w.layout.Spaces = append(w.layout.Spaces, herdrapp.Space{ID: space, Tabs: []herdrapp.Tab{{ID: tab, Terminals: []herdrapp.Pane{{Terminal: term, Pane: pane}}}}})
	case "tab.new":
		tab = fmt.Sprintf("tb9%d", w.next)
		for i := range w.layout.Spaces {
			if w.layout.Spaces[i].ID == space {
				w.layout.Spaces[i].Tabs = append(w.layout.Spaces[i].Tabs, herdrapp.Tab{ID: tab, Terminals: []herdrapp.Pane{{Terminal: term, Pane: pane}}})
			}
		}
	}
	return herdrapp.Placed{Space: space, Tab: tab, Terminal: term}, nil
}

func (w *fakeWindow) Layout(context.Context) (herdrapp.Layout, error) { return w.layout, nil }
func (w *fakeWindow) NewSpace(_ context.Context, name, folder, tab string, argv []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "space.new "+name+" "+folder+" tab="+tab)
	return w.place("space.new", "", "", argv)
}
func (w *fakeWindow) NewTab(_ context.Context, space, name, folder string, argv []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "tab.new "+space+" "+name+" "+folder)
	return w.place("tab.new", space, "", argv)
}
func (w *fakeWindow) Split(_ context.Context, pane string, argv []string) (herdrapp.Placed, error) {
	w.calls = append(w.calls, "pane.split "+pane)
	p, err := w.place("pane.split", "", "", argv)
	return herdrapp.Placed{Terminal: p.Terminal}, err
}

type fakeCore struct {
	w      *fakeWindow
	marks  []string
	broken map[string]bool // terminals whose program never starts
}

func (c *fakeCore) Get(_ context.Context, addr string) (Terminal, error) {
	if c.broken[addr] {
		return Terminal{Address: addr, State: "live", Foreground: []string{"/bin/zsh", "-i"}}, nil
	}
	return Terminal{Address: addr, State: "live", Foreground: []string{"/bin/" + c.w.kinds[addr]}}, nil
}

func (c *fakeCore) Mark(_ context.Context, addr string, id Identity) error {
	c.marks = append(c.marks, addr+" "+id.Kind+" "+id.State)
	return nil
}

func row(kind, session, term, cwd string, loc Location) Row {
	return Row{Kind: kind, Session: session, Terminal: term, Sources: []string{term}, Cwd: cwd,
		Argv: []string{"/bin/" + kind, session}, Action: ActionRestore, Location: loc}
}

func env(t *testing.T, w *fakeWindow, c *fakeCore) ApplyEnv {
	return ApplyEnv{Window: w, Core: c, Markers: Markers{Dir: t.TempDir()}, Now: func() time.Time { return now },
		Sleep: func(context.Context, time.Duration) error { return nil }}
}

func newFakes() (*fakeWindow, *fakeCore) {
	w := &fakeWindow{kinds: map[string]string{}, fail: map[string]bool{}}
	return w, &fakeCore{w: w, broken: map[string]bool{}}
}

func TestApplyTwoPanesInOneTab(t *testing.T) {
	w, c := newFakes()
	loc := Location{SpaceID: "spgone", TabID: "tbold", SpaceName: "Projects", TabName: "drift"}
	rows := []Row{row("claude", sidA, "t1", "/w/a", loc), row("agy", sidB, "t2", "/w/a", loc)}
	res := Apply(context.Background(), env(t, w, c), rows)
	want := []string{"space.new Projects /w/a tab=drift", "pane.split p91"}
	if strings.Join(w.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", w.calls, want)
	}
	for _, r := range res {
		if r.Action != ActionResumed {
			t.Errorf("%s: %s %s", r.Row.Session, r.Action, r.Reason)
		}
	}
	for _, m := range []string{"t1 claude restored", "t2 agy restored", "t91 claude ", "t92 agy "} {
		if !strings.Contains(strings.Join(c.marks, "|"), m) {
			t.Errorf("marks %q missing %q", c.marks, m)
		}
	}
}

func TestApplyReusesOpenSpaceAndSeparateCwdGetsItsOwnTab(t *testing.T) {
	w, c := newFakes()
	w.layout.Spaces = []herdrapp.Space{{ID: "spopen", Name: "Projects", Folder: "/w"}}
	loc := Location{SpaceID: "spgone", TabID: "tbold", SpaceName: "Projects", TabName: "drift"}
	rows := []Row{row("codex", sidA, "t1", "/w/a", loc), row("pi", sidB, "t2", "/w/b", loc)}
	Apply(context.Background(), env(t, w, c), rows)
	want := []string{"tab.new spopen drift /w/a", "tab.new spopen drift /w/b"}
	if strings.Join(w.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", w.calls, want)
	}
}

func TestApplyNoLocationGoesToRestoredSpace(t *testing.T) {
	w, c := newFakes()
	rows := []Row{row("codex", sidA, "t1", "/w/a", Location{}), row("pi", sidB, "t2", "/w/b", Location{})}
	Apply(context.Background(), env(t, w, c), rows)
	want := []string{"space.new restored /w/a tab=", "tab.new sp91  /w/b"}
	if strings.Join(w.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", w.calls, want)
	}
}

func TestApplyRefusedAndLiveRowsNeverRun(t *testing.T) {
	w, c := newFakes()
	refused := row("pi", sidA, "t1", "/tmp", Location{})
	refused.Action, refused.Reason, refused.Argv = ActionRefused, "cwd refused", nil
	live := row("pi", sidB, "t2", "/w", Location{})
	live.Action = ActionSkippedLive
	res := Apply(context.Background(), env(t, w, c), []Row{refused, live})
	if len(w.calls) != 0 || len(c.marks) != 0 {
		t.Errorf("calls %q marks %q, want none", w.calls, c.marks)
	}
	if res[0].Action != ActionRefused || res[1].Action != ActionSkippedLive {
		t.Errorf("results = %+v", res)
	}
}

func TestApplyUnconfirmedIsFailedAndKeepsTheRecord(t *testing.T) {
	w, c := newFakes()
	c.broken["t91"] = true
	e := env(t, w, c)
	res := Apply(context.Background(), e, []Row{row("codex", sidA, "t1", "/w", Location{})})
	if res[0].Action != ActionFailed || !strings.Contains(res[0].Reason, "t91") {
		t.Errorf("result = %+v", res[0])
	}
	if len(c.marks) != 0 {
		t.Errorf("a failed restore labelled %q", c.marks)
	}
	// The marker stays, so a rerun inside two minutes does not start it again.
	if _, ok := e.Markers.Load(now)[Key("codex", sidA)]; !ok {
		t.Error("in-flight marker cleared after a failure")
	}
}

func TestApplyLaunchErrorClearsMarker(t *testing.T) {
	w, c := newFakes()
	w.fail["space.new"] = true
	e := env(t, w, c)
	res := Apply(context.Background(), e, []Row{row("codex", sidA, "t1", "/w", Location{})})
	if res[0].Action != ActionFailed {
		t.Errorf("result = %+v", res[0])
	}
	if len(e.Markers.Load(now)) != 0 {
		t.Error("marker kept for a launch that never started")
	}
}

func TestDismissLabelsEverySource(t *testing.T) {
	_, c := newFakes()
	r := row("codex", sidA, "t2", "/w", Location{})
	r.Sources = []string{"t1", "t2"}
	res := Dismiss(context.Background(), c, []Row{r})
	if res[0].Action != ActionDismissed || strings.Join(c.marks, "|") != "t1 codex dismissed|t2 codex dismissed" {
		t.Errorf("res %+v marks %q", res, c.marks)
	}
}

func TestMarkersExpire(t *testing.T) {
	m := Markers{Dir: t.TempDir()}
	if err := m.Set("codex", sidA, now.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("pi", sidB, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("pi", "../../x", now); err == nil {
		t.Error("marker written for an invalid session")
	}
	got := m.Load(now)
	if len(got) != 1 || got[Key("pi", sidB)].IsZero() {
		t.Errorf("markers = %v", got)
	}
}

func TestAuditRoundTrip(t *testing.T) {
	dir := t.TempDir()
	e := []AuditEntry{{RunID: "r1", Harness: "pi", Session: sidA, Action: ActionResumed}, {RunID: "r1", Harness: "codex", Session: sidB, Action: ActionRefused, Reason: "cwd refused"}}
	if err := AppendAudit(dir, e); err != nil {
		t.Fatal(err)
	}
	if err := AppendAudit(dir, e[:1]); err != nil {
		t.Fatal(err)
	}
	got, err := ReadAudit(dir, 2)
	if err != nil || len(got) != 2 || got[1].Action != ActionResumed || got[0].Reason != "cwd refused" {
		t.Errorf("got %+v, %v", got, err)
	}
}
