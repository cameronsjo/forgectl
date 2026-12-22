package cli

// The review queue is gone. These tests cover what is left of it on disk — a
// `queued` record from an older build — and how the removed commands now parse.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
	netpkg "github.com/cameronsjo/forgectl/internal/net"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// prDrainRunner fakes gh (pr view resolves a valid head), git (clone
// succeeds), and tmux (session/window lifecycle) — new-window fails on the
// 1-indexed call numbers named in failOn.
func prDrainRunner(failOn map[int]error) *exec.FakeRunner {
	created := false
	call := 0
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		switch {
		case name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "view":
			return `{"headRefName":"feature","headRefOid":"abc123",` +
				`"headRepositoryOwner":{"login":"cameronsjo"},"headRepository":{"name":"forgectl"}}`, nil
		case name == "git" && len(args) > 0 && args[0] == "clone":
			return "", nil
		case name == "tmux" && len(args) > 0:
			switch args[0] {
			case "-V":
				return "tmux 3.7b", nil
			case "display-message":
				return "123\x1f456\x1f@0", nil
			case "list-windows":
				return "", nil
			case "list-sessions":
				if created {
					return "123\x1f456\x1f$1\x1fforgectl\x1f1\x1f0\x1f0\x1f/tmp", nil
				}
				return "", nil
			case "new-session":
				created = true
				return "123\x1f456\x1f$1", nil
			case "new-window":
				call++
				if err, ok := failOn[call]; ok {
					return "", err
				}
				return fmt.Sprintf("123\x1f456\x1f@%d", call), nil
			}
		}
		return "", nil
	}}
}

func drainCmdClient(t *testing.T, run *exec.FakeRunner) (*pr.Client, string) {
	t.Helper()
	fakeClaudeBin(t)
	reviewTempRoot(t)
	dir := t.TempDir()
	client := pr.New(run, pr.WithSessionsDir(dir), pr.WithFindingsDir(t.TempDir()),
		pr.WithTmuxSession("forgectl"), pr.WithTTYCheck(func() bool { return false }),
		pr.WithDispatchWait(func(context.Context) error { return nil }))
	return client, dir
}

// seedQueuedFixture writes the record an older build's `pr <ref> --queue`
// left, byte for byte in its own format rather than through this build's
// writers, and returns its path.
func seedQueuedFixture(t *testing.T, dir string, ref pr.Ref, createdAt time.Time) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"workspace": "", "ref": ref.String(), "agent": "claude",
		"createdAt": createdAt, "version": 2, "phase": "queued", "revision": 1,
	})
	if err != nil {
		t.Fatalf("encode queued record: %v", err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%d-%d.json", ref.Owner, ref.Repo, ref.Number, createdAt.UnixNano()))
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("seed queued record: %v", err)
	}
	return path
}

func runPr(t *testing.T, client *pr.Client, cfg config.Config, args ...string) (stdout string, err error) {
	t.Helper()
	cmd := newPrCmdForClient(cfg, client, netpkg.New(prDrainRunner(nil)), filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	out := new(strings.Builder)
	cmd.SetOut(out)
	cmd.SetErr(new(strings.Builder))
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(context.Background())
	return out.String(), err
}

var queuedTestRef = pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 1}

func queuedPhases(t *testing.T, client *pr.Client) []pr.Phase {
	t.Helper()
	summaries, unreadable, err := client.List(context.Background())
	if err != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, err)
	}
	phases := make([]pr.Phase, 0, len(summaries))
	for _, s := range summaries {
		phases = append(phases, s.Phase())
	}
	return phases
}

func TestPr_ListsAndTearsDownAnOlderQueuedRecord(t *testing.T) {
	client, dir := drainCmdClient(t, prDrainRunner(nil))
	path := seedQueuedFixture(t, dir, queuedTestRef, time.Now().UTC())

	stdout, err := runPr(t, client, config.Config{}, "list")
	if err != nil {
		t.Fatalf("pr list: %v", err)
	}
	if !strings.Contains(stdout, queuedTestRef.String()) || !strings.Contains(stdout, "queued") {
		t.Errorf("pr list = %q, want the queued record", stdout)
	}
	if _, err := runPr(t, client, config.Config{}, "teardown", path); err != nil {
		t.Fatalf("pr teardown: %v", err)
	}
	if got := queuedPhases(t, client); len(got) != 0 {
		t.Errorf("records after teardown = %v, want none", got)
	}
}

func TestPr_LaunchReplacesAnOlderQueuedRecord(t *testing.T) {
	client, dir := drainCmdClient(t, prDrainRunner(nil))
	seedQueuedFixture(t, dir, queuedTestRef, time.Now().UTC())

	if _, err := runPr(t, client, config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}, queuedTestRef.String(), "--no-verify"); err != nil {
		t.Fatalf("pr %s: %v", queuedTestRef, err)
	}
	if got := queuedPhases(t, client); len(got) != 1 || got[0] != pr.PhaseActive {
		t.Errorf("record phases = %v, want one active record", got)
	}
}

// TestPr_RemovedQueueCommandsParseAsRefs pins how the removed verbs fail: they
// are no longer subcommands, so `pr` reads each as a PR reference and refuses
// it, leaving nothing behind.
func TestPr_RemovedQueueCommandsParseAsRefs(t *testing.T) {
	for _, verb := range []string{"queue", "drain"} {
		t.Run(verb, func(t *testing.T) {
			client, _ := drainCmdClient(t, prDrainRunner(nil))
			_, err := runPr(t, client, config.Config{}, verb)
			if err == nil || !strings.Contains(err.Error(), "unrecognized PR reference") {
				t.Errorf("pr %s = %v, want the unrecognized-reference error", verb, err)
			}
			if got := queuedPhases(t, client); len(got) != 0 {
				t.Errorf("pr %s wrote records: %v", verb, got)
			}
		})
	}
}

func TestPr_QueueFlagIsGone(t *testing.T) {
	client, _ := drainCmdClient(t, prDrainRunner(nil))
	_, err := runPr(t, client, config.Config{}, queuedTestRef.String(), "--queue")
	if err == nil || !strings.Contains(err.Error(), "unknown flag: --queue") {
		t.Errorf("pr --queue = %v, want an unknown-flag error", err)
	}
}
