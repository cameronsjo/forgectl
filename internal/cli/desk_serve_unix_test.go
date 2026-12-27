//go:build unix

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/module"
)

func TestDeskServe_RefusesNonLoopbackBind(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8765", ":8765", "192.168.1.5:80", "example.com:80"} {
		dir := t.TempDir()
		cmd := newDeskServeCmd(&dir, module.Deps{})
		cmd.SetArgs([]string{"--addr", addr})
		err := cmd.ExecuteContext(t.Context())
		var ec interface{ ExitCode() int }
		if err == nil || !errors.As(err, &ec) || ec.ExitCode() != deskExitUsage {
			t.Errorf("--addr %s: err %v, want a usage error", addr, err)
		}
	}
}

func TestDeskServe_RefusesBadAllowHost(t *testing.T) {
	for _, host := range []string{"", "a..b", "evil.com:80", "x/y", ".lead"} {
		dir := t.TempDir()
		cmd := newDeskServeCmd(&dir, module.Deps{})
		cmd.SetArgs([]string{"--allow-host", host})
		err := cmd.ExecuteContext(t.Context())
		var ec interface{ ExitCode() int }
		if err == nil || !errors.As(err, &ec) || ec.ExitCode() != deskExitUsage {
			t.Errorf("--allow-host %q: err %v, want a usage error", host, err)
		}
	}
}

func TestValidHostName(t *testing.T) {
	cases := map[string]bool{
		"mymac.tail1234.ts.net": true,
		"localhost":             true,
		"":                      false,
		"a..b":                  false,
		"evil.com:80":           false,
		"x/y":                   false,
		".lead":                 false,
	}
	for h, want := range cases {
		if got := validHostName(h); got != want {
			t.Errorf("validHostName(%q) = %v, want %v", h, got, want)
		}
	}
}

func writeFakeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil { //nolint:gosec // G306: executable test fixture
		t.Fatal(err)
	}
	return p
}

func TestDeskServe_ExecsSiblingAndForwardsFlags(t *testing.T) {
	cellar := t.TempDir()
	binDir := t.TempDir()
	realSelf := writeFakeExecutable(t, cellar, "forgectl")
	siblingHelper := writeFakeExecutable(t, cellar, deskServeBinaryName)
	linkSelf := filepath.Join(binDir, "forgectl")
	if err := os.Symlink(realSelf, linkSelf); err != nil {
		t.Fatal(err)
	}
	pathHelper := writeFakeExecutable(t, t.TempDir(), deskServeBinaryName)

	var gotBin string
	var gotArgv, gotEnv []string
	prev := currentDeskServeRuntime
	currentDeskServeRuntime = func() deskServeRuntime {
		return deskServeRuntime{
			executable:   func() (string, error) { return linkSelf, nil },
			evalSymlinks: filepath.EvalSymlinks,
			lookPath:     func(string) (string, error) { return pathHelper, nil },
			exec: func(bin string, argv, env []string) error {
				gotBin, gotArgv, gotEnv = bin, argv, env
				return nil
			},
			environ: func() []string { return []string{"DESK_TEST=1"} },
		}
	}
	t.Cleanup(func() { currentDeskServeRuntime = prev })

	deskDir := t.TempDir()
	cmd := newDeskServeCmd(&deskDir, module.Deps{})
	cmd.SetArgs([]string{"--addr", "127.0.0.1:8765", "--allow-host", "mymac.tail1234.ts.net", "--allow-host", "localhost", "--rotate-token"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if gotBin != siblingHelper {
		t.Errorf("bin = %q, want sibling %q (before PATH %q)", gotBin, siblingHelper, pathHelper)
	}
	wantArgv := []string{
		siblingHelper,
		"--addr", "127.0.0.1:8765",
		"--dir", deskDir,
		"--allow-host", "mymac.tail1234.ts.net",
		"--allow-host", "localhost",
		"--rotate-token",
	}
	if !slices.Equal(gotArgv, wantArgv) {
		t.Errorf("argv = %v, want %v", gotArgv, wantArgv)
	}
	if !slices.Equal(gotEnv, []string{"DESK_TEST=1"}) {
		t.Errorf("env = %v, want [DESK_TEST=1]", gotEnv)
	}
}

func TestDeskServe_FallsBackToAbsolutePATHAndRejectsRelative(t *testing.T) {
	pathHelper := writeFakeExecutable(t, t.TempDir(), deskServeBinaryName)

	var gotBin string
	prev := currentDeskServeRuntime
	t.Cleanup(func() { currentDeskServeRuntime = prev })

	currentDeskServeRuntime = func() deskServeRuntime {
		return deskServeRuntime{
			executable:   func() (string, error) { return filepath.Join(t.TempDir(), "forgectl"), nil },
			evalSymlinks: filepath.EvalSymlinks,
			lookPath:     func(string) (string, error) { return "./" + deskServeBinaryName, nil },
			exec:         func(bin string, _, _ []string) error { gotBin = bin; return nil },
			environ:      func() []string { return nil },
		}
	}
	emptyDir := ""
	cmd := newDeskServeCmd(&emptyDir, module.Deps{})
	err := cmd.ExecuteContext(t.Context())
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("relative LookPath err = %v, want clean missing-binary error", err)
	}
	if gotBin != "" {
		t.Fatalf("relative binary %q must never be executed", gotBin)
	}

	currentDeskServeRuntime = func() deskServeRuntime {
		return deskServeRuntime{
			executable:   func() (string, error) { return filepath.Join(t.TempDir(), "forgectl"), nil },
			evalSymlinks: filepath.EvalSymlinks,
			lookPath:     func(string) (string, error) { return pathHelper, nil },
			exec:         func(bin string, _, _ []string) error { gotBin = bin; return nil },
			environ:      func() []string { return nil },
		}
	}
	cmd = newDeskServeCmd(&emptyDir, module.Deps{})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("PATH fallback err = %v", err)
	}
	if gotBin != pathHelper {
		t.Errorf("bin = %q, want %q", gotBin, pathHelper)
	}
}
