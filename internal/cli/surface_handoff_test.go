//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// handoffEnv puts an hc stub on PATH that logs its argv to the returned file
// and runs body, isolates the state and harness homes, and returns a target
// folder and a brief file in it.
func handoffEnv(t *testing.T, body string) (target, brief, hcLog, state string) {
	t.Helper()
	bin := t.TempDir()
	hcLog = filepath.Join(t.TempDir(), "hc.log")
	script := "#!/bin/sh\necho \"$*\" >> '" + hcLog + "'\n" + body
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: a backend stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	state = t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HC_SESSION", "")
	var err error
	if target, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	brief = filepath.Join(target, "handoff.md")
	if err := os.WriteFile(brief, []byte("Pick up the release notes where I left off.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return target, brief, hcLog, state
}

func runLaunchCmd(t *testing.T, deps module.Deps, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newSurfaceLaunchCmd(deps)
	var o, e bytes.Buffer
	cmd.SetOut(&o)
	cmd.SetErr(&e)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(t.Context())
	return o.String(), e.String(), err
}

// assertNoWorkerState fails when a handoff left any worker state behind: a
// ledger under XDG_STATE_HOME, or a .claude/worktrees in the target.
func assertNoWorkerState(t *testing.T, state, target string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(state, "forgectl")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the handoff wrote forgectl state (a ledger row?): %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the handoff created .claude in the target (a worktree?): %v", err)
	}
}

// TestSurfaceHandoffDryRun is CAM-2556's preview: --brief @file without
// --worktree previews an interactive launch with the brief's path, no worker
// half, never calls hc, and writes no ledger or worktree. The brief's text is
// never printed.
func TestSurfaceHandoffDryRun(t *testing.T) {
	target, brief, hcLog, state := handoffEnv(t, "exit 1\n")
	deps := dryRunDeps(t)

	out, _, err := runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief, "--dry-run", "--json")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if keys := mapKeys(got); !reflect.DeepEqual(keys, []string{"dry_run", "handoff", "harness", "name", "surface", "target"}) {
		t.Errorf("keys = %v, want a handoff and no worker", keys)
	}
	if h, _ := got["handoff"].(map[string]any); h["brief"] != brief {
		t.Errorf("handoff = %v, want brief %s", got["handoff"], brief)
	}
	if strings.Contains(out, "release notes") {
		t.Errorf("the preview printed the brief's text:\n%s", out)
	}

	out, _, err = runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief, "--dry-run")
	if err != nil {
		t.Fatalf("dry run text: %v", err)
	}
	if !strings.Contains(out, "handoff_brief="+brief+"\n") || strings.Contains(out, "worktree=") || strings.Contains(out, "ledger_row=") {
		t.Errorf("text preview:\n%s", out)
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the dry run called hc: %v", err)
	}
	assertNoWorkerState(t, state, target)
}

// TestSurfaceHandoffLaunchStartsInTheBackground drives a real handoff to hc's
// create, which the stub refuses. The create carries --bg (the session never
// takes focus), the handoff's name, --parent and the herdr-app space; no
// worker state is written; and the refusal exits non-zero naming the brief.
func TestSurfaceHandoffLaunchStartsInTheBackground(t *testing.T) {
	target, brief, hcLog, state := handoffEnv(t, `case "$1" in
server) echo '{"core":{"id":"c1"}}'; exit 0;;
run) echo '{"error":{"kind":"invalid_params","message":"no"}}' >&2; exit 1;;
esac
exit 1
`)
	deps := dryRunDeps(t)

	_, stderr, err := runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief,
		"--parent", "t7", "--herdr-space", "s1")
	if err == nil {
		t.Fatal("a refused create reported success")
	}
	if !strings.Contains(stderr, "the handoff did not launch; its brief is "+safePath(brief)) {
		t.Errorf("stderr does not say hc refused and name the brief:\n%s", stderr)
	}
	logged, rerr := os.ReadFile(hcLog) //nolint:gosec // G304: the test's own log
	if rerr != nil {
		t.Fatalf("hc was never called: %v", rerr)
	}
	var create []string
	for line := range strings.SplitSeq(string(logged), "\n") {
		if strings.HasPrefix(line, "run ") {
			create = strings.Fields(line)
		}
	}
	if create == nil {
		t.Fatalf("no hc run in:\n%s", logged)
	}
	hasPair := func(flag, value string) bool {
		for i := 0; i+1 < len(create); i++ {
			if create[i] == flag && create[i+1] == value {
				return true
			}
		}
		return false
	}
	if !slices.Contains(create, "--bg") {
		t.Errorf("hc run %q lacks --bg: the session would take focus", create)
	}
	for _, want := range [][2]string{{"--name", "notes"}, {"--cwd", target}, {"--parent", "t7"}, {"--label", "herdr.space=s1"}} {
		if !hasPair(want[0], want[1]) {
			t.Errorf("hc run %q lacks %q", create, want)
		}
	}
	if strings.Contains(string(logged), "release notes") {
		t.Errorf("the brief reached hc's argv:\n%s", logged)
	}
	assertNoWorkerState(t, state, target)
}

// TestSurfaceHandoffRefusals: every way a handoff is refused exits 2 before hc
// is called, and every refusal after the brief's path is known names it.
func TestSurfaceHandoffRefusals(t *testing.T) {
	target, brief, hcLog, state := handoffEnv(t, "exit 1\n")
	deps := dryRunDeps(t)
	bad := filepath.Join(target, "bad.md")
	if err := os.WriteFile(bad, []byte("look \x1b[31mhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(target, "missing.md")

	for name, c := range map[string]struct {
		args      []string
		want      string
		namesPath string
	}{
		"inline text":        {[]string{"--surface", "hc", "--name", "n", "--brief", "do it"}, "must be @<file>", ""},
		"rex":                {[]string{"--surface", "rex", "--name", "n", "--brief", "@" + brief}, "unknown surface backend", brief},
		"herdr":              {[]string{"--surface", "herdr", "--name", "n", "--brief", "@" + brief}, "legacy herdr", brief},
		"unknown surface":    {[]string{"--surface", "screen", "--name", "n", "--brief", "@" + brief}, "unknown surface backend", brief},
		"herdr with space":   {[]string{"--surface", "herdr", "--name", "n", "--brief", "@" + brief, "--herdr-space", "s1"}, "--herdr-space needs --surface hc", brief},
		"no name":            {[]string{"--surface", "hc", "--brief", "@" + brief}, "needs --name", brief},
		"name hc refuses":    {[]string{"--surface", "hc", "--name", "t7", "--brief", "@" + brief}, "", brief},
		"parent not address": {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + brief, "--parent", "me"}, "--parent", brief},
		"missing file":       {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + missing}, "brief file", missing},
		"control character":  {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + bad}, "control or invisible", bad},
		"model":              {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + brief, "--model", "sonnet"}, "need --worktree", brief},
		"profile":            {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + brief, "--profile", "work"}, "need --worktree", brief},
		"inherit-mode":       {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + brief, "--inherit-mode", "plan"}, "need --worktree", brief},
		"empty parent":       {[]string{"--surface", "hc", "--name", "n", "--brief", "@" + brief, "--parent", ""}, "--parent is empty", brief},
		"no surface":         {[]string{"--name", "n", "--brief", "@" + brief}, "--surface is required", brief},
	} {
		t.Run(name, func(t *testing.T) {
			_, stderr, err := runLaunchCmd(t, deps, append([]string{target}, c.args...)...)
			if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("exit %d (%v), want %d naming %q", ExitCode(err), err, exitUsage, c.want)
			}
			named := strings.Contains(stderr, "its brief is")
			if c.namesPath == "" && named {
				t.Errorf("stderr names a brief path for a refusal before one is known:\n%s", stderr)
			}
			if c.namesPath != "" && !strings.Contains(stderr, "its brief is "+safePath(c.namesPath)) {
				t.Errorf("stderr does not name %s:\n%s", c.namesPath, stderr)
			}
		})
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refusal called hc: %v", err)
	}
	assertNoWorkerState(t, state, target)
}

// TestSurfaceHandoffKeepsTheTrustCheck: a claude handoff into a folder the
// account has not trusted is refused as a plain interactive launch is, and
// the refusal names the brief.
func TestSurfaceHandoffKeepsTheTrustCheck(t *testing.T) {
	target, brief, hcLog, _ := handoffEnv(t, "exit 1\n")
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	deps := dryRunDeps(t)
	deps.Cfg.Launch.Defaults = config.LaunchDefaults{Harness: "claude", BinaryPath: stubHarness(t)}

	writeClaudeConfig(t, cfgDir, `{"projects":{"/nowhere":{"hasTrustDialogAccepted":true}}}`)
	for _, dry := range []bool{true, false} {
		args := []string{target, "--surface", "hc", "--name", "notes", "--brief", "@" + brief, "--here"}
		if dry {
			args = append(args, "--dry-run")
		}
		_, stderr, err := runLaunchCmd(t, deps, args...)
		if !errors.Is(err, errUntrustedFolder) {
			t.Fatalf("dry=%t: err = %v, want errUntrustedFolder", dry, err)
		}
		if !strings.Contains(stderr, "its brief is "+safePath(brief)) {
			t.Errorf("dry=%t: stderr does not name the brief:\n%s", dry, stderr)
		}
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an untrusted handoff called hc: %v", err)
	}

	writeClaudeConfig(t, cfgDir, `{"projects":{"`+filepath.ToSlash(target)+`":{"hasTrustDialogAccepted":true}}}`)
	if _, _, err := runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief, "--here", "--dry-run"); err != nil {
		t.Fatalf("trusted: %v", err)
	}
}

// TestSurfaceHandoffPromptIsTheBriefAsWritten: the handoff's invocation is
// the interactive launch's with the brief, verbatim, as its first turn: no
// REPORT marker, launch envelope or provenance note, and no worker parts.
func TestSurfaceHandoffPromptIsTheBriefAsWritten(t *testing.T) {
	target := t.TempDir()
	cfg := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "claude", BinaryPath: stubHarness(t)}}
	plain, err := buildSurfaceLaunchInvocation(cfg, target, nil, nil, "", true, "", false, false, "", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	const brief = "Pick up the release notes.\n\nThen stop."
	built, err := buildSurfaceLaunchInvocation(cfg, target, nil, nil, "", true, "", false, false, brief, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	args := built.Invocation.Args
	if n := len(args); n < 2 || args[n-2] != "--" || args[n-1] != brief {
		t.Fatalf("argv %q, want it to end with -- and the brief as written", args)
	}
	if !slices.Equal(args[:len(args)-2], plain.Invocation.Args) || built.Worker || built.SessionID != "" {
		t.Fatalf("handoff argv %q (worker=%t), want the plain launch's %q and the brief", args, built.Worker, plain.Invocation.Args)
	}
	if !slices.Equal(built.Invocation.Env, plain.Invocation.Env) {
		t.Error("the handoff's environment differs from the plain launch's")
	}
}

// A plain launch still refuses the hc placement flags.
func TestSurfacePlainLaunchRefusesPlacement(t *testing.T) {
	for _, flag := range []string{"--parent", "--herdr-space"} {
		_, _, err := runLaunchCmd(t, dryRunDeps(t), t.TempDir(), "--surface", "hc", flag, "t7", "--dry-run")
		if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), "need --worktree, --read-only or a handoff --brief") {
			t.Fatalf("%s: exit %d (%v)", flag, ExitCode(err), err)
		}
	}
}

// TestSurfaceHandoffUnknownOutcomeSaysSo: when hc's create may have landed
// (a reply without an address, and a reconcile listing that fails), the
// failure line says the handoff may have launched rather than that it did
// not, and still names the brief.
func TestSurfaceHandoffUnknownOutcomeSaysSo(t *testing.T) {
	target, brief, _, _ := handoffEnv(t, `case "$1" in
server) echo '{"core":{"id":"c1"}}'; exit 0;;
run) echo '{}'; exit 0;;
esac
exit 1
`)
	_, stderr, err := runLaunchCmd(t, dryRunDeps(t), target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief)
	if err == nil {
		t.Fatal("an unknown outcome reported success")
	}
	if !strings.Contains(stderr, "the handoff may have launched") || !strings.Contains(stderr, "its brief is "+safePath(brief)) ||
		strings.Contains(stderr, "did not launch") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

// TestHandoffFailureLine pins what each launch outcome lets a failed handoff
// say.
func TestHandoffFailureLine(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"refused":          {&surface.LaunchError{Outcome: backend.NotMutated}, "did not launch"},
		"created, closed":  {&surface.LaunchError{Outcome: backend.RefKnown, Cleanup: backend.CleanupClosed}, "did not launch"},
		"created, gone":    {&surface.LaunchError{Outcome: backend.RefKnown, Cleanup: backend.CleanupAlreadyGone}, "did not launch"},
		"created, failed":  {&surface.LaunchError{Outcome: backend.RefKnown, Cleanup: backend.CleanupFailed}, "may have launched"},
		"unknown":          {&surface.LaunchError{Outcome: backend.OutcomeUnknown}, "may have launched"},
		"not a launch err": {errors.New("boom"), "may have launched"},
	} {
		t.Run(name, func(t *testing.T) {
			h := &handoffBrief{path: "/b.md"}
			h.launchFailed(c.err)
			if got := h.failureLine(); !strings.Contains(got, c.want) || !strings.Contains(got, "/b.md") {
				t.Errorf("line %q, want %q and the path", got, c.want)
			}
		})
	}
	h := &handoffBrief{path: "/b.md"}
	h.launched()
	if got := h.failureLine(); !strings.Contains(got, "launched, but its result could not be printed") {
		t.Errorf("after launch: %q", got)
	}
}

// TestSurfaceHandoffPostureCeiling: a handoff whose interactive profile is
// looser than auto (claude) or workspace-write/on-request (codex) is refused
// before hc is called, naming the brief; the same profile still launches
// plainly, and a profile at the ceiling still hands off.
func TestSurfaceHandoffPostureCeiling(t *testing.T) {
	target, brief, hcLog, _ := handoffEnv(t, "exit 1\n")
	claude := stubHarness(t)
	codex := stubHarness(t)
	for name, c := range map[string]struct {
		defaults config.LaunchDefaults
		refused  bool
	}{
		"claude bypassPermissions": {config.LaunchDefaults{Harness: "claude", BinaryPath: claude, PermissionMode: "bypassPermissions"}, true},
		"claude auto":              {config.LaunchDefaults{Harness: "claude", BinaryPath: claude, PermissionMode: "auto"}, false},
		"claude unset":             {config.LaunchDefaults{Harness: "claude", BinaryPath: claude}, false},
		"codex never":              {config.LaunchDefaults{Harness: "codex", CodexBinaryPath: codex, Sandbox: "workspace-write", ApprovalPolicy: "never"}, true},
		"codex full access":        {config.LaunchDefaults{Harness: "codex", CodexBinaryPath: codex, Sandbox: "danger-full-access", ApprovalPolicy: "on-request"}, true},
		"codex at the ceiling":     {config.LaunchDefaults{Harness: "codex", CodexBinaryPath: codex, Sandbox: "workspace-write", ApprovalPolicy: "on-request"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			deps := dryRunDeps(t)
			deps.Cfg.Launch.Defaults = c.defaults
			_, stderr, err := runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--brief", "@"+brief, "--here", "--dry-run")
			if c.refused {
				if !errors.Is(err, launch.ErrHandoffPosture) || !strings.Contains(stderr, "its brief is "+safePath(brief)) {
					t.Fatalf("err = %v, stderr %q; want ErrHandoffPosture naming the brief", err, stderr)
				}
				// The plain launch's posture checks are unchanged.
				if _, _, err := runLaunchCmd(t, deps, target, "--surface", "hc", "--name", "notes", "--here", "--dry-run"); err != nil {
					t.Fatalf("plain launch: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("handoff: %v", err)
			}
		})
	}
	if _, err := os.Stat(hcLog); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a dry run called hc: %v", err)
	}
}
