package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// codexUsageFixture puts the captured codex session where a worker in wt
// would have written it, and returns that worker's row.
func codexUsageFixture(t *testing.T, home, wt, name string) worker.Row {
	t.Helper()
	b, err := os.ReadFile("../surface/worker/testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "sessions", "2026", "12", "24")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "@CWD@", filepath.ToSlash(wt))
	if err := os.WriteFile(filepath.Join(dir, "rollout-"+name+".jsonl"), []byte(text), 0o600); err != nil { //nolint:gosec // G703: a path under t.TempDir
		t.Fatal(err)
	}
	return worker.Row{Name: "w1", Harness: "codex", Worktree: wt, StartedAt: time.Date(2026, 12, 24, 5, 20, 0, 0, time.UTC)}
}

func TestCodexWorkerUsage(t *testing.T) {
	home, wt := t.TempDir(), t.TempDir()
	row := codexUsageFixture(t, home, wt, "a")
	report := func(res workerUsageResult, asJSON bool) (string, error) {
		cmd := &cobra.Command{}
		var o bytes.Buffer
		cmd.SetOut(&o)
		err := reportWorkerUsage(cmd, res, asJSON)
		return o.String(), err
	}

	out, err := report(codexWorkerUsage(row, "/repo", home, false), true)
	if err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	var got struct {
		Usage struct {
			CostUSD        float64           `json:"costUsd"`
			ByModel        []json.RawMessage `json:"byModel"`
			Priced         bool              `json:"priced"`
			UnpricedModels []string          `json:"unpricedModels"`
		} `json:"usage"`
		Tokens   worker.CodexTokens  `json:"tokens"`
		LastTurn worker.CodexTurn    `json:"last_turn"`
		Turns    *[]worker.CodexTurn `json:"turns"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if got.Usage.Priced || got.Usage.ByModel == nil || len(got.Usage.UnpricedModels) != 1 || got.Usage.UnpricedModels[0] != "gpt-5.5" {
		t.Errorf("usage = %+v, want an unpriced gpt-5.5", got.Usage)
	}
	if got.Tokens.Total != 3150 || got.LastTurn.State != worker.CodexTurnDone || got.LastTurn.Tokens.Total != 2100 {
		t.Errorf("tokens %+v, last turn %+v", got.Tokens, got.LastTurn)
	}
	if got.Turns != nil {
		t.Errorf("turns printed without --turns: %+v", *got.Turns)
	}

	out, err = report(codexWorkerUsage(row, "/repo", home, true), false)
	if err != nil || strings.Count(out, "\nturn: done at 2026-12-24T05:20:40Z, ") != 2 || !strings.Contains(out, "no price for gpt-5.5") {
		t.Errorf("--turns text = %q, %v", out, err)
	}

	// A second session in the worktree is noted, never added in.
	codexUsageFixture(t, home, wt, "b")
	if res := codexWorkerUsage(row, "/repo", home, false); res.Tokens.Total != 3150 || !strings.Contains(res.Note, "newest of 2") {
		t.Errorf("two sessions: tokens %+v, note %q", res.Tokens, res.Note)
	}

	if out, err := report(codexWorkerUsage(row, "/repo", t.TempDir(), false), true); ExitCode(err) != exitFailed || !strings.Contains(out, "no codex session for this worker") {
		t.Errorf("no session: exit %d, %s", ExitCode(err), out)
	}
}

func TestCodexHomeFor(t *testing.T) {
	inherited, profile := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", inherited)
	if got := codexHomeFor(config.LaunchConfig{}, t.TempDir()); got != inherited {
		t.Errorf("inherited: %q, want %q", got, inherited)
	}
	lc := config.LaunchConfig{Defaults: config.LaunchDefaults{Env: map[string]string{"CODEX_HOME": profile}}}
	if got := codexHomeFor(lc, t.TempDir()); got != profile {
		t.Errorf("profile env: %q, want %q", got, profile)
	}
}
