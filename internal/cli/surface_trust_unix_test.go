//go:build unix

package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestSurfaceLaunchDryRun_RefusesAnUntrustedFolder is forgectl#1240 through
// the command: --dry-run refuses a claude launch into a folder the account
// has not trusted, and passes once it is.
func TestSurfaceLaunchDryRun_RefusesAnUntrustedFolder(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	target, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults = config.LaunchDefaults{Harness: "claude", BinaryPath: stubHarness(t)}
	run := func() error {
		cmd := newSurfaceLaunchCmd(deps)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{target, "--surface", "hc", "--dry-run", "--here"})
		return cmd.ExecuteContext(t.Context())
	}

	writeClaudeConfig(t, cfgDir, `{"projects":{"/nowhere":{"hasTrustDialogAccepted":true}}}`)
	if err := run(); !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("untrusted: err = %v, want errUntrustedFolder", err)
	}
	writeClaudeConfig(t, cfgDir, `{"projects":{"`+filepath.ToSlash(target)+`":{"hasTrustDialogAccepted":true}}}`)
	if err := run(); err != nil {
		t.Fatalf("trusted: %v", err)
	}
}

// TestSurfaceLaunchDryRun_RefusesAnUntrustedCodexFolder is the codex half of
// forgectl#1240: --dry-run refuses a codex launch into a repository its
// CODEX_HOME has no trust entry for, and passes once the root has one.
func TestSurfaceLaunchDryRun_RefusesAnUntrustedCodexFolder(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	repo := dryRunRepo(t)

	deps := dryRunDeps(t)
	run := func() error {
		cmd := newSurfaceLaunchCmd(deps)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{repo, "--surface", "hc", "--dry-run", "--here"})
		return cmd.ExecuteContext(t.Context())
	}

	writeCodexConfig(t, codexHome, "[projects.\"/nowhere\"]\ntrust_level = \"trusted\"\n")
	if err := run(); !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("untrusted: err = %v, want errUntrustedFolder", err)
	}
	writeCodexConfig(t, codexHome, "[projects.\""+filepath.ToSlash(repo)+"\"]\ntrust_level = \"trusted\"\n")
	if err := run(); err != nil {
		t.Fatalf("trusted: %v", err)
	}
}

// TestSurfaceWorkerLaunchDryRun_RefusesAnUntrustedPiFolder is forgectl#1585
// through the command: a pi worker's --dry-run into a repository with project
// resources pi asks about, and no saved decision in its agent dir, is
// refused, and passes once the root is trusted.
func TestSurfaceWorkerLaunchDryRun_RefusesAnUntrustedPiFolder(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HERDR_SESSION", "dryrun")
	agentDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	top := dryRunRepo(t)
	if err := os.MkdirAll(filepath.Join(top, ".pi", "extensions"), 0o750); err != nil {
		t.Fatal(err)
	}

	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults = config.LaunchDefaults{Harness: "pi", PiBinaryPath: stubHarness(t)}
	run := func() error {
		cmd := newSurfaceLaunchCmd(deps)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{top, "--surface", "hc", "--worktree", "feat/w1", "--name", "w1", "--dry-run"})
		return cmd.ExecuteContext(t.Context())
	}

	if err := run(); !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("untrusted: err = %v, want errUntrustedFolder", err)
	}
	writePiFile(t, agentDir, "trust.json", `{"`+filepath.ToSlash(top)+`":true}`)
	if err := run(); err != nil {
		t.Fatalf("trusted: %v", err)
	}
}
