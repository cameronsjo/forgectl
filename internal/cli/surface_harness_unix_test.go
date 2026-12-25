//go:build unix

package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
)

// A plain surface launch takes a declared harness; a worker launch refuses it
// before it creates anything.
func TestSurfaceLaunch_DeclaredHarness(t *testing.T) {
	top := dryRunRepo(t)
	state, bin := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	marker := filepath.Join(t.TempDir(), "hc-ran")
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\n: > '"+marker+"'\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	deps := dryRunDeps(t)
	deps.Cfg.Launch.Harnesses = map[string]config.LaunchHarness{"mycli": {
		Bin: stubHarness(t), PermissionModes: map[string][]string{"plan": {"--mode", "plan"}},
	}}
	run := func(args ...string) (string, error) {
		cmd := newSurfaceLaunchCmd(deps)
		var o, e bytes.Buffer
		cmd.SetOut(&o)
		cmd.SetErr(&e)
		cmd.SetArgs(append([]string{top, "--surface", "hc", "--name", "w1", "--harness", "mycli"}, args...))
		err := cmd.ExecuteContext(t.Context())
		return o.String(), err
	}

	if out, err := run("--dry-run"); err != nil || !strings.Contains(out, "harness=mycli\n") {
		t.Errorf("plain launch: %v\n%s", err, out)
	}
	before := repoSnapshot(t, top)
	for _, extra := range [][]string{{"--worktree", "feat/x"}, {"--worktree", "feat/x", "--dry-run"}} {
		if _, err := run(extra...); !errors.Is(err, launch.ErrWorkerPosture) {
			t.Errorf("worker %v: %v, want ErrWorkerPosture", extra, err)
		}
	}
	if after := repoSnapshot(t, top); after != before {
		t.Errorf("the refused worker changed the repo:\nbefore %s\nafter  %s", before, after)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("the refused worker wrote to the state dir: %v", entries)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("hc was called: %v", err)
	}
}
