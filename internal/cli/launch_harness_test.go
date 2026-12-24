package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestDeclaredHarness_CLI drives a [launch.harnesses] harness through the real
// binary: launch, which, config and doctor (#1543).
func TestDeclaredHarness_CLI(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(tmp, "agy")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '<%s>' \"$@\"\n"), 0o700); err != nil { //nolint:gosec // test fixture executable
		t.Fatal(err)
	}
	// Both the Linux and the macOS config location, under a temp HOME.
	paths := []string{
		filepath.Join(tmp, ".config", "forgectl", "config.toml"),
		filepath.Join(tmp, "Library", "Application Support", "forgectl", "config.toml"),
	}
	write := func(body string, mode os.FileMode) {
		t.Helper()
		for _, p := range paths {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(args ...string) (string, string, error) {
		cmd := exec.CommandContext(t.Context(), builtBinPath, args...) //nolint:gosec // G204: built test binary
		cmd.Dir = tmp
		cmd.Env = []string{"HOME=" + tmp, "XDG_CONFIG_HOME=" + filepath.Join(tmp, ".config"), "PATH=" + os.Getenv("PATH")}
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		return out.String(), errOut.String(), err
	}

	body := "[launch.defaults]\nharness = \"agy\"\nmodel = \"m1\"\n" +
		"[launch.harnesses.agy]\nbin = " + jsonString(t, stub) + "\npassthrough_subcommands = [\"mcp\"]\nprint_flags = [\"-p\"]\n" +
		"[launch.harnesses.agy.permission_modes]\nplan = [\"--mode\", \"plan\"]\n"
	write(body, 0o600)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"launch", "--", "task"}, "<--mode><plan><task>"},
		{[]string{"launch", "mcp", "list"}, "<mcp><list>"},
		{[]string{"launch", "-p", "hi"}, "<--mode><plan><-p><hi>"},
	} {
		out, stderr, err := run(tc.args...)
		if err != nil || out != tc.want {
			t.Errorf("%v: stdout %q, err %v, want %q\nstderr: %s", tc.args, out, err, tc.want, stderr)
		}
	}

	out, stderr, err := run("launch", "which", "--json")
	if err != nil {
		t.Fatalf("which --json: %v\n%s", err, stderr)
	}
	var doc launchWhichJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Harness != "agy" || !slices.Equal(doc.UnmappedFields, []string{"model"}) || doc.Worker == nil || doc.Worker.Refused == "" {
		t.Errorf("which --json = %s", out)
	}
	if out, _, err = run("launch", "which"); err != nil || !strings.Contains(out, "not passed") {
		t.Errorf("which = %v\n%s", err, out)
	}
	if out, _, err = run("config"); err != nil || !strings.Contains(out, "launch.bin") || !strings.Contains(out, stub) {
		t.Errorf("config does not show the declared harness's binary: %v\n%s", err, out)
	}
	if out, stderr, err = run("launch", "doctor"); err != nil || !strings.Contains(out, "agy found") {
		t.Errorf("doctor: %v\n%s%s", err, out, stderr)
	}

	// An invalid table the profile does not use fails doctor, not the launch.
	write(body+"[launch.harnesses.other]\nbin = \"./other\"\n", 0o600)
	if out, _, err = run("launch", "doctor"); err == nil || !strings.Contains(out, "[launch.harnesses.other]") {
		t.Errorf("doctor passed an invalid table: %v\n%s", err, out)
	}
	if _, stderr, err = run("launch", "--", "task"); err != nil {
		t.Errorf("an unused invalid table refused the launch: %v\n%s", err, stderr)
	}

	// The harness is found on PATH, so only the table came from the file.
	write(strings.Replace(body, "bin = "+jsonString(t, stub), "", 1), 0o666)
	if out, stderr, err = run("launch", "--", "task"); err == nil || !strings.Contains(stderr, "not trusted") {
		t.Errorf("a config others can write chose a harness: %v\n%s%s", err, out, stderr)
	}
}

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
	deps.Cfg.Launch.Harnesses = map[string]config.LaunchHarness{"agy": {Bin: stubHarness(t)}}
	run := func(args ...string) (string, error) {
		cmd := newSurfaceLaunchCmd(deps)
		var o, e bytes.Buffer
		cmd.SetOut(&o)
		cmd.SetErr(&e)
		cmd.SetArgs(append([]string{top, "--surface", "hc", "--name", "w1", "--harness", "agy"}, args...))
		err := cmd.ExecuteContext(t.Context())
		return o.String(), err
	}

	if out, err := run("--dry-run"); err != nil || !strings.Contains(out, "harness=agy\n") {
		t.Errorf("plain launch: %v\n%s", err, out)
	}
	before := repoSnapshot(t, top)
	for _, extra := range [][]string{{"--worktree", "feat/x"}, {"--worktree", "feat/x", "--dry-run"}} {
		if _, err := run(extra...); !errors.Is(err, errDeclaredHarnessWorker) {
			t.Errorf("worker %v: %v, want errDeclaredHarnessWorker", extra, err)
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

func TestAgentKind(t *testing.T) {
	for harness, want := range map[string]string{"claude": "claude", "codex": "codex", "pi": "pi", "agy": ""} {
		if got := agentKind(harness); got != want {
			t.Errorf("agentKind(%q) = %q, want %q", harness, got, want)
		}
	}
}
