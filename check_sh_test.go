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
