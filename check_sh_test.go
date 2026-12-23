package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCheckShGofmtSkipsDeletedTrackedFiles pins that the gofmt step of
// scripts/check.sh passes when a tracked Go file was deleted without
// `git rm`. git still lists such a file, and gofmt fails on a path that is
// not on disk, so without the filter the step reports a formatting failure
// that does not exist.
func TestCheckShGofmtSkipsDeletedTrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Fatalf("gofmt is not on PATH: %v", err)
	}
	script, err := os.ReadFile("scripts/check.sh")
	if err != nil {
		t.Fatalf("read scripts/check.sh: %v", err)
	}

	repo := t.TempDir()
	writeCheckShFile(t, repo, "scripts/check.sh", string(script))
	runGit(t, repo, "init")
	runGit(t, repo, "config", "user.name", "Forgectl Test")
	runGit(t, repo, "config", "user.email", "forgectl-test@example.invalid")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	writeCheckShFile(t, repo, "a.go", "package a\n")
	writeCheckShFile(t, repo, "b.go", "package a\n")
	runGit(t, repo, "add", "a.go", "b.go")
	runGit(t, repo, "commit", "-m", "two formatted files")

	if err := os.Remove(filepath.Join(repo, "b.go")); err != nil {
		t.Fatalf("delete b.go: %v", err)
	}
	if output, err := runCheckShGofmt(t, repo); err != nil {
		t.Fatalf("gofmt step failed with an unstaged deletion: %v\n%s", err, output)
	}

	// Positive control: the step still fails on a file that is not formatted.
	writeCheckShFile(t, repo, "c.go", "package a\nfunc  F() {}\n")
	output, err := runCheckShGofmt(t, repo)
	if err == nil {
		t.Fatalf("gofmt step passed with an unformatted file:\n%s", output)
	}
	if !strings.Contains(output, "Not gofmt-formatted:\nc.go") {
		t.Fatalf("gofmt step did not name c.go:\n%s", output)
	}
}

// TestCheckShNoTest pins `scripts/check.sh --no-test`, the mode a worker's
// stop check runs: every step but the tests, without the tools only the tests
// need, and a summary that says the tests did not run. go is a stub that logs
// its arguments, so only the script's choice of steps is under test.
//
// Mutation that turns it red: run the "test" step in either mode, or need rg,
// sops or age with --no-test.
func TestCheckShNoTest(t *testing.T) {
	script, err := os.ReadFile("scripts/check.sh")
	if err != nil {
		t.Fatalf("read scripts/check.sh: %v", err)
	}
	repo := t.TempDir()
	writeCheckShFile(t, repo, "scripts/check.sh", string(script))
	writeCheckShFile(t, repo, "go.mod", "module example.invalid/a\n\ngo 1.26.8\n")
	writeCheckShFile(t, repo, "a.go", "package a\n")
	runGit(t, repo, "init")
	runGit(t, repo, "config", "user.name", "Forgectl Test")
	runGit(t, repo, "config", "user.email", "forgectl-test@example.invalid")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "one formatted file")
	runGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")

	// A PATH holding only what the script itself uses: no rg, sops or age.
	bin := t.TempDir()
	for _, tool := range []string{"bash", "awk", "dirname", "env", "git", "gofmt", "xargs"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("%s is not on PATH: %v", tool, err)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatalf("link %s: %v", tool, err)
		}
	}
	calls := filepath.Join(t.TempDir(), "go-calls")
	stub := "#!/bin/sh\necho \"$*\" >>\"$GO_CALLS\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(stub), 0o700); err != nil { //nolint:gosec // G306: the stub must be executable
		t.Fatalf("write the go stub: %v", err)
	}
	run := func(args ...string) (output, goCalls string, err error) {
		if err := os.WriteFile(calls, nil, 0o600); err != nil {
			t.Fatalf("reset the go call log: %v", err)
		}
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.Join(repo, "scripts", "check.sh")}, args...)...) //nolint:gosec // G204: a copy of scripts/check.sh under t.TempDir, fixed arguments
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "PATH="+bin, "GO_CALLS="+calls)
		out, err := cmd.CombinedOutput()
		logged, readErr := os.ReadFile(calls) //nolint:gosec // G304: the log this test names under t.TempDir
		if readErr != nil {
			t.Fatalf("read the go call log: %v", readErr)
		}
		return string(out), string(logged), err
	}

	output, goCalls, err := run("--no-test")
	if err != nil {
		t.Fatalf("--no-test failed: %v\n%s", err, output)
	}
	if strings.Contains(goCalls, "test ") {
		t.Errorf("--no-test ran the tests; go calls:\n%s", goCalls)
	}
	for _, want := range []string{"build ./...\n", "vet ./...\n", "golangci-lint@"} {
		if !strings.Contains(goCalls, want) {
			t.Errorf("--no-test did not run %q; go calls:\n%s", want, goCalls)
		}
	}
	if n := strings.Count(goCalls, "vet ./...\n"); n != 3 {
		t.Errorf("--no-test ran go vet %d times, want 3 (this platform, windows, freebsd)", n)
	}
	if !strings.Contains(output, "ok: gofmt") {
		t.Errorf("--no-test did not run gofmt:\n%s", output)
	}
	if !strings.Contains(output, "tests NOT run") {
		t.Errorf("--no-test did not say the tests were not run:\n%s", output)
	}

	// A failing step still fails the run, and still says the tests did not run.
	writeCheckShFile(t, repo, "b.go", "package a\nfunc  F() {}\n")
	output, _, err = run("--no-test")
	if err == nil || !strings.Contains(output, "tests NOT run") {
		t.Errorf("--no-test with an unformatted file: err %v; want a failure that says the tests were not run:\n%s", err, output)
	}
	if err := os.Remove(filepath.Join(repo, "b.go")); err != nil {
		t.Fatalf("remove b.go: %v", err)
	}

	// Positive control: without the flag the tests run, and their missing
	// tools are failures.
	output, goCalls, err = run()
	if err == nil {
		t.Fatalf("the full run passed without rg, sops and age:\n%s", output)
	}
	if !strings.Contains(goCalls, "test ./...\n") {
		t.Errorf("the full run did not run the tests; go calls:\n%s", goCalls)
	}
	for _, tool := range []string{"rg", "sops", "age", "age-keygen"} {
		if !strings.Contains(output, "missing tool: "+tool+"\n") {
			t.Errorf("the full run did not name the missing tool %s:\n%s", tool, output)
		}
	}
}

func runCheckShGofmt(t *testing.T, repo string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repo, "scripts", "check.sh"), "gofmt") //nolint:gosec // G204: a copy of scripts/check.sh under t.TempDir, fixed arguments
	cmd.Dir = repo
	output, err := cmd.CombinedOutput()
	return string(output), err
}

func writeCheckShFile(t *testing.T, repo, name, contents string) {
	t.Helper()
	path := filepath.Join(repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil { //nolint:gosec // G703: fixed fixture names under t.TempDir
		t.Fatalf("write %s: %v", name, err)
	}
}
