//go:build unix

package cli

import (
	"context"
	"errors"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
)

// profileCfg is a config with one [surface.profiles] entry, work, at dir.
func profileCfg(dir string) config.Config {
	return config.Config{Surface: config.SurfaceConfig{Profiles: map[string]config.SurfaceProfile{"work": {ConfigDir: dir}}}}
}

// TestSurfaceLaunchProfileRefusals: --profile and --model need --worktree, an
// unknown profile and a flag-shaped model are refused before anything runs.
func TestSurfaceLaunchProfileRefusals(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	for name, c := range map[string]struct {
		opts surfaceLaunchOptions
		want string
	}{
		"profile without worktree": {surfaceLaunchOptions{Backend: "hc", Profile: "work"}, "need --worktree"},
		"model without worktree":   {surfaceLaunchOptions{Backend: "hc", Model: "sonnet"}, "need --worktree"},
		"unknown profile":          {surfaceLaunchOptions{Backend: "hc", Worktree: "feat/x", DisplayName: "w1", Profile: "personal"}, "--profile: no such [surface.profiles] entry"},
		"model as a flag":          {surfaceLaunchOptions{Backend: "hc", Worktree: "feat/x", DisplayName: "w1", Model: "-p"}, "--model: a model is"},
		"profile on codex":         {surfaceLaunchOptions{Backend: "hc", Worktree: "feat/x", DisplayName: "w1", Profile: "work", Harness: "codex"}, "claude workers only"},
	} {
		t.Run(name, func(t *testing.T) {
			err := runSurfaceLaunch(cmd, module.Deps{Cfg: profileCfg("/cfg/work")}, c.opts)
			if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("exit %d (%v), want %d naming %q", ExitCode(err), err, exitUsage, c.want)
			}
		})
	}
}

// TestWorkerProfileReachesEnvAndTranscript drives the real build step: a
// spec's profile dir becomes the worker's CLAUDE_CONFIG_DIR, its model the
// --model value, and the ledger row's transcript sits under that dir.
func TestWorkerProfileReachesEnvAndTranscript(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/launcher/claude")
	led := testWorkerLedger(t)
	var launched []launch.Invocation
	spec := workerSpec{name: "w1", branch: "feat/w1", harness: "claude", configDir: "/cfg/work", model: "sonnet"}
	if _, err := attemptWorker(context.Background(), led, "w1", "feat/w1", inProcessStepsFor(t, led, &launched, spec)); err != nil {
		t.Fatalf("attemptWorker: %v", err)
	}
	if len(launched) != 1 {
		t.Fatalf("launched %d", len(launched))
	}
	if got := envOf(launched[0].Env, "CLAUDE_CONFIG_DIR"); got != "/cfg/work" {
		t.Fatalf("worker CLAUDE_CONFIG_DIR = %q, want the profile's /cfg/work", got)
	}
	if i := slices.Index(launched[0].Args, "--model"); i < 0 || launched[0].Args[i+1] != "sonnet" {
		t.Fatalf("argv %q: want --model sonnet", launched[0].Args)
	}
	if row := onlyRow(t, led); !strings.HasPrefix(row.Transcript, "/cfg/work/projects/") {
		t.Fatalf("transcript %q, want one under the profile's config dir", row.Transcript)
	}

	// No profile: the launcher's CLAUDE_CONFIG_DIR passes through as before.
	led = testWorkerLedger(t)
	launched = nil
	if _, err := attemptWorker(context.Background(), led, "w1", "feat/w1", inProcessSteps(t, led, &launched)); err != nil {
		t.Fatalf("attemptWorker: %v", err)
	}
	if got := envOf(launched[0].Env, "CLAUDE_CONFIG_DIR"); got != "/launcher/claude" {
		t.Fatalf("no profile: CLAUDE_CONFIG_DIR = %q, want the launcher's", got)
	}
	if row := onlyRow(t, led); !strings.HasPrefix(row.Transcript, "/launcher/claude/projects/") {
		t.Fatalf("no profile: transcript %q", row.Transcript)
	}
}

// TestCheckProfileHarness: --profile is refused, before the worktree exists,
// for a worker whose harness the launch config makes codex, not only for an
// explicit --harness codex.
func TestCheckProfileHarness(t *testing.T) {
	codexCfg := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "codex"}}
	wt := "/repo/x/.claude/worktrees/w1"
	if err := checkProfileHarness(codexCfg, wt, workerSpec{configDir: "/cfg/work"}); !errors.Is(err, errProfileNotClaude) {
		t.Fatalf("codex from config: %v, want errProfileNotClaude", err)
	}
	if err := checkProfileHarness(codexCfg, wt, workerSpec{configDir: "/cfg/work", harness: "claude"}); err != nil {
		t.Fatalf("--harness claude over a codex config: %v", err)
	}
	if err := checkProfileHarness(codexCfg, wt, workerSpec{}); err != nil {
		t.Fatalf("no profile: %v", err)
	}
	if err := checkProfileHarness(config.LaunchConfig{}, wt, workerSpec{configDir: "/cfg/work"}); err != nil {
		t.Fatalf("claude by default: %v", err)
	}
	declared := config.LaunchConfig{
		Defaults:  config.LaunchDefaults{Harness: "mycli"},
		Harnesses: map[string]config.LaunchHarness{"mycli": {}},
	}
	if err := checkProfileHarness(declared, wt, workerSpec{}); !errors.Is(err, launch.ErrWorkerPosture) {
		t.Fatalf("declared harness from config: %v, want ErrWorkerPosture", err)
	}
	if err := checkProfileHarness(declared, wt, workerSpec{harness: "agy"}); !errors.Is(err, launch.ErrWorkerPosture) {
		t.Fatalf("--harness agy over a declared harness: %v, want ErrWorkerPosture", err)
	}
	if err := checkProfileHarness(declared, wt, workerSpec{harness: "codex"}); err != nil {
		t.Fatalf("--harness codex over a declared harness: %v", err)
	}
	if err := checkProfileHarness(config.LaunchConfig{}, wt, workerSpec{harness: "agy"}); !errors.Is(err, launch.ErrWorkerPosture) {
		t.Fatalf("--harness agy with empty harnesses: %v, want ErrWorkerPosture", err)
	}
	if err := checkProfileHarness(config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "agy"}}, wt, workerSpec{}); !errors.Is(err, launch.ErrWorkerPosture) {
		t.Fatalf("agy from config with empty harnesses: %v, want ErrWorkerPosture", err)
	}
}

func envOf(env []string, key string) string {
	v := ""
	for _, e := range env {
		if k, val, ok := strings.Cut(e, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// gitTop makes a git repo and returns its top level.
func gitTop(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	//nolint:gosec // G204: a fixed tool name with arguments this test constructed
	if out, err := osexec.CommandContext(t.Context(), "git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	top, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	return top
}
