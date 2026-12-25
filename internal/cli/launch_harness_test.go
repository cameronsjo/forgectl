package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestDeclaredHarness_CLI drives a [launch.harnesses] harness through the real
// binary: launch, which, config and doctor (#1543).
func TestDeclaredHarness_CLI(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(tmp, "mycli")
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

	body := "[launch.defaults]\nharness = \"mycli\"\nmodel = \"m1\"\n" +
		"[launch.harnesses.mycli]\nbin = " + jsonString(t, stub) + "\npassthrough_subcommands = [\"mcp\"]\nprint_flags = [\"-p\"]\n" +
		"[launch.harnesses.mycli.permission_modes]\nplan = [\"--mode\", \"plan\"]\n"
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
	if doc.Harness != "mycli" || !slices.Equal(doc.UnmappedFields, []string{"model"}) || doc.Worker == nil || doc.Worker.Refused == "" {
		t.Errorf("which --json = %s", out)
	}
	if out, _, err = run("launch", "which"); err != nil || !strings.Contains(out, "not passed") {
		t.Errorf("which = %v\n%s", err, out)
	}
	if out, _, err = run("config"); err != nil || !strings.Contains(out, "launch.bin") || !strings.Contains(out, stub) {
		t.Errorf("config does not show the declared harness's binary: %v\n%s", err, out)
	}
	if out, stderr, err = run("launch", "doctor"); err != nil || !strings.Contains(out, "mycli found") {
		t.Errorf("doctor: %v\n%s%s", err, out, stderr)
	}

	// A mode the table lacks: which reports the refusal the launch gives.
	write(strings.Replace(body, "plan = ", "auto = ", 1), 0o600)
	if _, stderr, err = run("launch", "--", "task"); err == nil || !strings.Contains(stderr, "has no plan") {
		t.Errorf("an unmapped mode launched: %v\n%s", err, stderr)
	}
	if out, _, err = run("launch", "which", "--json"); err != nil || !strings.Contains(out, "has no plan") {
		t.Errorf("which --json hides the refusal: %v\n%s", err, out)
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

	// Merging a legacy file rewrites config.toml as a private file, which must
	// not turn that harness into a trusted one.
	legacy := filepath.Join(tmp, ".config", "claunch", "claunch.conf")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("[[project]]\nmatch = \"/elsewhere\"\nmodel = \"opus\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if out, stderr, err = run("launch", "--", "task"); err == nil || !strings.Contains(stderr, "not trusted") {
			t.Errorf("launch %d with a legacy file to merge: %v\n%s%s", i+1, err, out, stderr)
		}
	}
}

func TestAgentKind(t *testing.T) {
	for harness, want := range map[string]string{"claude": "claude", "codex": "codex", "pi": "pi", "agy": "agy", "mycli": ""} {
		if got := agentKind(harness); got != want {
			t.Errorf("agentKind(%q) = %q, want %q", harness, got, want)
		}
	}
}
