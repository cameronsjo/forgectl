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
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
)

func TestSurfaceLaunchAgyYoloDryRunAndRefusals(t *testing.T) {
	top := dryRunRepo(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("FORGECTL_AGY_BIN", "")

	agyBin := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { //nolint:gosec // G306: harness stub must be executable
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "hc-ran")
	hcScript := "#!/bin/sh\necho \"$@\" >> '" + marker + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte(hcScript), 0o700); err != nil { //nolint:gosec // G306: backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	deps := module.Deps{
		Runner: exec.OSRunner{},
		Cfg: config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness:        "claude",
			PermissionMode: "auto",
			AllowDanger:    new(true),
			AgyBinaryPath:  agyBin,
		}}},
	}

	run := func(args ...string) (string, error) {
		cmd := newSurfaceLaunchCmd(deps)
		var o, e bytes.Buffer
		cmd.SetOut(&o)
		cmd.SetErr(&e)
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(t.Context())
		return o.String(), err
	}

	before := repoSnapshot(t, top)

	// Interactive --harness agy --yolo --dry-run succeeds and never runs hc.
	out, err := run(top, "--surface", "hc", "--name", "w1", "--harness", "agy", "--yolo", "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for _, want := range []string{"dry_run=true\n", "surface=hc\n", "name=w1\n", "harness=agy\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview lacks %q:\n%s", want, out)
		}
	}

	// Non-interactive modes fail closed before touching repo, state dir, or hc.
	refusals := []struct {
		name string
		args []string
		want error
	}{
		{
			name: "worktree worker",
			args: []string{top, "--surface", "hc", "--name", "w1", "--harness", "agy", "--worktree", "feat/w1", "--yolo"},
			want: launch.ErrWorkerPosture,
		},
		{
			name: "read-only worker",
			args: []string{top, "--surface", "hc", "--name", "w1", "--harness", "agy", "--read-only", "--yolo"},
			want: launch.ErrWorkerPosture,
		},
		{
			name: "handoff brief",
			args: []string{top, "--surface", "hc", "--name", "w1", "--harness", "agy", "--brief", "do work", "--yolo"},
			want: launch.ErrHandoffPosture,
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := run(tc.args...); !errors.Is(err, tc.want) || ExitCode(err) != exitUsage {
				t.Fatalf("err = %v (exit %d), want %v (exit %d)", err, ExitCode(err), tc.want, exitUsage)
			}
		})
	}

	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("surface launch called hc: %v", err)
	}
	if after := repoSnapshot(t, top); after != before {
		t.Errorf("repo changed:\nbefore %s\nafter  %s", before, after)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("state dir modified: %v", entries)
	}
}
