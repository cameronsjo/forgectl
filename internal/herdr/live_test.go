package herdr

import (
	"context"
	"os"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// TestLiveSession runs the session and fork gates and the read calls against the herdr session
// this test runs inside. It is read-only and skipped unless HERDR_LIVE=1:
//
//	HERDR_LIVE=1 go test ./internal/herdr/ -run TestLiveSession -v
func TestLiveSession(t *testing.T) {
	if os.Getenv("HERDR_LIVE") != "1" {
		t.Skip("set HERDR_LIVE=1 inside a herdr pane to run against the live session")
	}
	ctx := context.Background()
	r := exec.OSRunner{}
	if err := CheckSession(os.LookupEnv); err != nil {
		t.Fatalf("CheckSession: %v", err)
	}
	c := New(r)
	panes, err := c.Panes(ctx)
	if err != nil || len(panes) == 0 {
		t.Fatalf("Panes = %d rows, %v", len(panes), err)
	}
	if panes[0].TerminalID == "" || panes[0].TabID == "" || panes[0].WorkspaceID == "" {
		t.Errorf("pane missing ids: %+v", panes[0])
	}
	if _, err := c.Agents(ctx); err != nil {
		t.Fatalf("Agents: %v", err)
	}
	if got, err := c.PaneGet(ctx, panes[0].PaneID); err != nil || got.TerminalID != panes[0].TerminalID {
		t.Fatalf("PaneGet = %+v, %v", got, err)
	}
}
