package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
)

func TestLaunch_AgyHarnessAndYoloFlags(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stubAgy := filepath.Join(tmp, "agy")
	if err := os.WriteFile(stubAgy, []byte("#!/bin/sh\nprintf '<%s>' \"$@\"\n"), 0o700); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	body := "[launch.defaults]\nharness = \"claude\"\nmodel = \"opus\"\npermission_mode = \"auto\"\nallow_danger = true\nagy_binary_path = " + jsonString(t, stubAgy) + "\n"
	for _, p := range []string{
		filepath.Join(tmp, ".config", "forgectl", "config.toml"),
		filepath.Join(tmp, "Library", "Application Support", "forgectl", "config.toml"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(extraEnv []string, args ...string) (string, string, error) {
		cmd := exec.CommandContext(t.Context(), builtBinPath, args...) //nolint:gosec // G204: built test binary
		cmd.Dir = tmp
		cmd.Env = append([]string{"HOME=" + tmp, "XDG_CONFIG_HOME=" + filepath.Join(tmp, ".config"), "PATH=" + os.Getenv("PATH")}, extraEnv...)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		return out.String(), errOut.String(), err
	}

	out, stderr, err := run(nil, "launch", "--harness", "agy", "--dry-run")
	if err != nil || !strings.Contains(out, "harness=agy\n") || !strings.Contains(out, stubAgy+" --sandbox --mode auto\n") {
		t.Errorf("auto dry-run: err=%v\nout=%s\nstderr=%s", err, out, stderr)
	}
	_, stderr, err = run(nil, "launch", "--harness=agy", "--yolo", "--dry-run")
	if err == nil || !strings.Contains(stderr, "stdout is a terminal") {
		t.Errorf("non-TTY yolo dry-run should refuse: err=%v\nstderr=%s", err, stderr)
	}
	if _, stderr, err = run(nil, "launch", "--no-danger", "--harness", "agy", "--yolo", "--dry-run"); err == nil || !strings.Contains(stderr, "--yolo") {
		t.Errorf("no-danger + yolo should refuse: err=%v stderr=%s", err, stderr)
	}
	if _, stderr, err = run([]string{"FORGECTL_LAUNCH_NO_DANGER=1"}, "launch", "--harness", "agy", "--yolo", "--dry-run"); err == nil || !strings.Contains(stderr, "--yolo") {
		t.Errorf("FORGECTL_LAUNCH_NO_DANGER=1 + yolo should refuse: err=%v stderr=%s", err, stderr)
	}
	out, stderr, err = run(nil, "launch", "--harness", "agy", "mcp", "list")
	if err != nil || out != "<mcp><list>" {
		t.Errorf("agy mcp list: err=%v out=%q stderr=%s", err, out, stderr)
	}
	out, stderr, err = run(nil, "launch", "which", "--harness", "agy", "--json")
	if err != nil || !strings.Contains(out, `"harness": "agy"`) || !strings.Contains(out, `"agy_skip_permissions": false`) {
		t.Errorf("which --harness agy: err=%v out=%s stderr=%s", err, out, stderr)
	}
}

func TestLaunchExec_AgySkipPermissionsTerminalAndNoDanger(t *testing.T) {
	stubAgy := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(stubAgy, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	t.Setenv("FORGECTL_AGY_BIN", "")
	t.Setenv("FORGECTL_LAUNCH_NO_DANGER", "")
	cfg := config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{
		Harness:        "claude",
		Model:          "opus",
		PermissionMode: "auto",
		AllowDanger:    new(true),
		AgyBinaryPath:  stubAgy,
	}}}
	got := pinLaunchStdoutTerminal(t, true)
	if err := launchExec(nil, cfg, []string{"--harness=agy", "--agy-skip-permissions"}); err != nil {
		t.Fatalf("TTY agy skip-permissions: %v", err)
	}
	if !slices.Equal(*got, []string{"--dangerously-skip-permissions", "--mode", "auto"}) {
		t.Fatalf("TTY agy skip-permissions argv = %q, want [--dangerously-skip-permissions --mode auto]", *got)
	}
	if err := launchExec(nil, cfg, []string{"--harness=agy", "--agy-skip-permissions", "--no-danger"}); err != nil {
		t.Fatalf("TTY agy skip-permissions + no-danger: %v", err)
	}
	if !slices.Equal(*got, []string{"--sandbox", "--mode", "auto"}) {
		t.Fatalf("TTY agy skip-permissions + no-danger argv = %q, want [--sandbox --mode auto]", *got)
	}
	gotNonTTY := pinLaunchStdoutTerminal(t, false)
	if err := launchExec(nil, cfg, []string{"--harness=agy", "--agy-skip-permissions"}); err != nil {
		t.Fatalf("non-TTY agy skip-permissions: %v", err)
	}
	if !slices.Equal(*gotNonTTY, []string{"--sandbox", "--mode", "auto"}) {
		t.Fatalf("non-TTY agy skip-permissions argv = %q, want [--sandbox --mode auto]", *gotNonTTY)
	}
}

func TestLaunchExec_AgyYoloRequiresTerminal(t *testing.T) {
	stubAgy := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(stubAgy, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	t.Setenv("FORGECTL_AGY_BIN", "")
	t.Setenv("FORGECTL_LAUNCH_NO_DANGER", "")
	cfg := config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{
		Harness:        "claude",
		Model:          "opus",
		PermissionMode: "auto",
		AllowDanger:    new(true),
		AgyBinaryPath:  stubAgy,
	}}}
	got := pinLaunchStdoutTerminal(t, true)
	if err := launchExec(nil, cfg, []string{"--harness=agy", "--yolo"}); err != nil {
		t.Fatalf("TTY agy yolo: %v", err)
	}
	if !slices.Equal(*got, []string{"--dangerously-skip-permissions"}) {
		t.Fatalf("TTY agy yolo argv = %q, want [--dangerously-skip-permissions]", *got)
	}
	pinLaunchStdoutTerminal(t, false)
	if err := launchExec(nil, cfg, []string{"--harness=agy", "--yolo"}); !errors.Is(err, launch.ErrNoDanger) {
		t.Fatalf("non-TTY agy yolo err = %v, want %v", err, launch.ErrNoDanger)
	}
}
