package herdr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdr/wire"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	root, err := os.OpenRoot("testdata")
	if err != nil {
		t.Fatalf("open testdata: %v", err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Errorf("close testdata: %v", err)
		}
	}()
	b, err := root.ReadFile(name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

// runnerFor returns a FakeRunner that answers every call with out and err.
func runnerFor(out string, err error) *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return out, err }}
}

func TestPanesAndAgentsDecodeFixtures(t *testing.T) {
	panes, err := New(runnerFor(fixture(t, "pane_list.json"), nil)).Panes(context.Background())
	if err != nil {
		t.Fatalf("Panes: %v", err)
	}
	if len(panes) != 18 {
		t.Fatalf("panes = %d, want 18", len(panes))
	}
	agents, err := New(runnerFor(fixture(t, "agent_list.json"), nil)).Agents(context.Background())
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	if len(agents) == 0 || agents[0].Agent == "" || agents[0].AgentSession == nil || agents[0].TerminalID == "" {
		t.Fatalf("agents[0] = %+v", agents[0])
	}
}

func TestGetsDecodeFixtures(t *testing.T) {
	pane, err := New(runnerFor(fixture(t, "pane_get.json"), nil)).PaneGet(context.Background(), "w1:p1")
	if err != nil || pane.PaneID == "" || pane.TerminalID == "" {
		t.Fatalf("PaneGet = %+v, %v", pane, err)
	}
}

func TestDecodeEdgeCases(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name    string
		out     string
		wantLen int
		wantErr bool
	}{
		{"empty list", `{"id":"x","result":{"type":"pane_list","panes":[]}}`, 0, false},
		{"list member missing reads as a shape change, not an empty session", `{"id":"x","result":{"type":"pane_list"}}`, 0, true},
		{"list member renamed", `{"id":"x","result":{"items":[]}}`, 0, true},
		{"list member null", `{"id":"x","result":{"panes":null}}`, 0, true},
		{"unknown extra fields", `{"id":"x","extra":1,"result":{"panes":[{"pane_id":"w1:p1","brand_new_field":{"a":1}}],"more":true}}`, 1, false},
		{"result missing", `{"id":"x"}`, 0, true},
		{"result null", `{"id":"x","result":null}`, 0, true},
		{"not json", `not json`, 0, true},
		{"empty output", ``, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := New(runnerFor(tt.out, nil)).Panes(ctx)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(got) != tt.wantLen {
				t.Errorf("len = %d, want %d", len(got), tt.wantLen)
			}
		})
	}
}

func TestNullFieldsDecodeToZeroValues(t *testing.T) {
	out := `{"id":"x","result":{"panes":[{"pane_id":"w1:p1","cwd":null,"agent":null,"agent_session":null}]}}`
	got, err := New(runnerFor(out, nil)).Panes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got[0].CWD != "" || got[0].Agent != "" || got[0].AgentSession != nil {
		t.Errorf("pane = %+v", got[0])
	}
}

func TestPaneGetRefusesBadInput(t *testing.T) {
	c := New(runnerFor("", nil))
	ctx := context.Background()
	for _, id := range []string{"", "-h", "--source"} {
		if _, err := c.PaneGet(ctx, id); err == nil {
			t.Errorf("PaneGet id %q accepted", id)
		}
	}
}

// mustHaveRows stops a join test that would otherwise iterate zero rows and
// pass without checking anything.
func mustHaveRows(t *testing.T, what string, n int, err error) {
	t.Helper()
	if err != nil || n == 0 {
		t.Fatalf("%s: %d rows, err %v; the join checks below would check nothing", what, n, err)
	}
}

func TestCheckIDRefusesUnsafeOperands(t *testing.T) {
	for name, id := range map[string]string{
		"empty":       "",
		"flag":        "--index",
		"newline":     "w1:t1\nw1:t2",
		"nul":         "w1\x00",
		"tab char":    "w1\t",
		"over length": strings.Repeat("a", wire.MaxOperandLen+1),
	} {
		if err := checkID("id", id); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, id := range []string{"w1", "w1:t3", "w7D:t17", "label with spaces", strings.Repeat("a", wire.MaxOperandLen)} {
		if err := checkID("id", id); err != nil {
			t.Errorf("%q refused: %v", id, err)
		}
	}
}

func TestFixturesJoin(t *testing.T) {
	ctx := context.Background()
	panes, err := New(runnerFor(fixture(t, "pane_list.json"), nil)).Panes(ctx)
	mustHaveRows(t, "panes", len(panes), err)
	agents, err := New(runnerFor(fixture(t, "agent_list.json"), nil)).Agents(ctx)
	mustHaveRows(t, "agents", len(agents), err)
	pane, err := New(runnerFor(fixture(t, "pane_get.json"), nil)).PaneGet(ctx, "w1:p1")
	mustHaveRows(t, "pane_get", len(pane.PaneID), err)

	paneByID := map[string]Pane{}
	for _, p := range panes {
		paneByID[p.PaneID] = p
		if !strings.HasPrefix(p.TabID, p.WorkspaceID+":") || !strings.HasPrefix(p.PaneID, p.WorkspaceID+":") {
			t.Errorf("pane %+v does not join its workspace", p)
		}
	}
	for _, a := range agents {
		if p, ok := paneByID[a.PaneID]; !ok || p.TerminalID != a.TerminalID || p.TabID != a.TabID {
			t.Errorf("agent %+v does not join pane_list", a)
		}
	}
	if p, ok := paneByID[pane.PaneID]; !ok || p.TerminalID != pane.TerminalID {
		t.Errorf("pane_get %+v does not join pane_list", pane)
	}
}

func TestFixturesContainNoLiveValues(t *testing.T) {
	var forbidden []string
	if h, err := os.Hostname(); err == nil {
		if short, _, _ := strings.Cut(h, "."); len(short) >= 4 {
			forbidden = append(forbidden, short)
		}
	}
	homePath := regexp.MustCompile(`/Users/[A-Za-z0-9._-]+`)
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join("testdata", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, f := range forbidden {
			if strings.Contains(s, f) {
				t.Errorf("%s contains this machine's hostname %q", e.Name(), f)
			}
		}
		for _, m := range homePath.FindAllString(s, -1) {
			if m != "/Users/example" {
				t.Errorf("%s has a home path %q, want only /Users/example", e.Name(), m)
			}
		}
		for _, re := range liveShapes {
			if m := re.FindString(s); m != "" {
				t.Errorf("%s matches live-value shape %s: %q", e.Name(), re, m)
			}
		}
	}
}

func TestChangedEnvelopeFixturesFailClosed(t *testing.T) {
	ctx := context.Background()
	if panes, err := New(runnerFor(fixture(t, "changed_result_envelope.json"), nil)).Panes(ctx); err == nil {
		t.Errorf("a renamed result envelope read as %d panes", len(panes))
	}
	ce := &exec.CommandError{Name: Binary, ExitCode: 1, Stderr: fixture(t, "changed_error_envelope.json")}
	_, err := New(runnerFor("", ce)).Panes(ctx)
	var he *Error
	if errors.As(err, &he) {
		t.Errorf("a code-less error envelope became *Error %+v", he)
	}
	if !errors.As(err, &ce) {
		t.Errorf("err = %v, want the wrapped *exec.CommandError", err)
	}
}

func TestReadTurnsAnExitZeroErrorEnvelopeIntoAnError(t *testing.T) {
	_, err := New(runnerFor(`{"error":{"code":"workspace_not_found","message":"nope"}}`, nil)).Panes(context.Background())
	var he *Error
	if !errors.As(err, &he) || he.Code != "workspace_not_found" {
		t.Errorf("err = %v, want *Error workspace_not_found", err)
	}
}

func TestReplyWithResultAndErrorReadsAsTheError(t *testing.T) {
	out := `{"id":"x","result":{"panes":[{"pane_id":"w1:p1"}]},"error":{"code":"pane_not_found","message":"m"}}`
	panes, err := New(runnerFor(out, nil)).Panes(context.Background())
	var he *Error
	if !errors.As(err, &he) || he.Code != "pane_not_found" {
		t.Errorf("Panes = %v, %v; want *Error pane_not_found", panes, err)
	}
}
