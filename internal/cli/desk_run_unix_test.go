// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/spf13/cobra"
)

// productionDeskEnviron is deskEnviron as the package set it, captured before
// init below replaces it.
var productionDeskEnviron = deskEnviron

// init gives every in-process test an environment with no refused key, so a
// test run inside a Claude Code session or a multiplexer pane sees what CI
// sees (the tree-walking --json tests reach `desk run` too). Tests of the
// refusal set deskEnviron themselves.
func init() { deskEnviron = func() []string { return nil } }

// stubDeskEnviron points the refusal check at env for one test.
func stubDeskEnviron(t *testing.T, env ...string) {
	t.Helper()
	prev := deskEnviron
	deskEnviron = func() []string { return slices.Clone(env) }
	t.Cleanup(func() { deskEnviron = prev })
}

func TestDeskEnviron_DefaultIsOSEnviron(t *testing.T) {
	if reflect.ValueOf(productionDeskEnviron).Pointer() != reflect.ValueOf(os.Environ).Pointer() {
		t.Fatal("deskEnviron must default to os.Environ")
	}
}

func TestDeskRunRefusedKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want []string
	}{
		{"claude code", []string{"CLAUDECODE=1"}, []string{"CLAUDECODE"}},
		{"claude session", []string{"CLAUDE_CODE_SESSION_ID=abc"}, []string{"CLAUDE_CODE_SESSION_ID"}},
		{"claude desk dir", []string{"CLAUDE_DESK_DIR=/x"}, []string{"CLAUDE_DESK_DIR"}},
		{"hc terminal", []string{"HC_TERMINAL_ID=t1"}, []string{"HC_TERMINAL_ID"}},
		{"hc scope", []string{"HC_SCOPE=tok"}, []string{"HC_SCOPE"}},
		{"tmux pane", []string{"TMUX_PANE=%1"}, []string{"TMUX_PANE"}},
		{"herdr pane", []string{"HERDR_PANE_ID=p"}, []string{"HERDR_PANE_ID"}},
		{"forgectl worker", []string{"FORGECTL_WORKER=w"}, []string{"FORGECTL_WORKER"}},
		{"desk item", []string{"FORGECTL_DESK_ITEM=01-a"}, []string{"FORGECTL_DESK_ITEM"}},
		{"ai agent", []string{"AI_AGENT=pi"}, []string{"AI_AGENT"}},
		{"pi agent", []string{"PI_CODING_AGENT=true"}, []string{"PI_CODING_AGENT"}},
		{"pi session", []string{"PI_SESSION_ID=s"}, []string{"PI_SESSION_ID"}},
		{"codex thread", []string{"CODEX_THREAD_ID=t"}, []string{"CODEX_THREAD_ID"}},
		{"codex session", []string{"CODEX_SESSION_ID=s"}, []string{"CODEX_SESSION_ID"}},
		{"codex tool call", []string{"CODEX_TOOL_CALL_ID=c"}, []string{"CODEX_TOOL_CALL_ID"}},
		{"codex version", []string{"CODEX_VERSION=0.169.0"}, []string{"CODEX_VERSION"}},
		{"codex ci", []string{"CODEX_CI=1"}, []string{"CODEX_CI"}},
		{"codex permission profile", []string{"CODEX_PERMISSION_PROFILE=p"}, []string{"CODEX_PERMISSION_PROFILE"}},
		{"codex apply patch", []string{"CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS=1"}, []string{"CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS"}},
		{"codex npm launcher", []string{"CODEX_MANAGED_BY_NPM=1"}, []string{"CODEX_MANAGED_BY_NPM"}},
		{"codex bun launcher", []string{"CODEX_MANAGED_BY_BUN=1"}, []string{"CODEX_MANAGED_BY_BUN"}},
		{"codex pnpm launcher", []string{"CODEX_MANAGED_BY_PNPM=1"}, []string{"CODEX_MANAGED_BY_PNPM"}},
		{"codex vite-plus launcher", []string{"CODEX_MANAGED_BY_VITE_PLUS=1"}, []string{"CODEX_MANAGED_BY_VITE_PLUS"}},
		{"codex package root", []string{"CODEX_MANAGED_PACKAGE_ROOT=/p"}, []string{"CODEX_MANAGED_PACKAGE_ROOT"}},
		{"codex sandbox", []string{"CODEX_SANDBOX=seatbelt"}, []string{"CODEX_SANDBOX"}},
		{"codex sandbox net", []string{"CODEX_SANDBOX_NETWORK_DISABLED=1"}, []string{"CODEX_SANDBOX_NETWORK_DISABLED"}},
		{"empty value counts", []string{"CLAUDECODE="}, []string{"CLAUDECODE"}},
		{"not refused", []string{"PATH=/bin", "HOME=/h", "DESK_DIR=/d", "CLAUDE_CONFIG_DIR=/c"}, nil},
		{"sorted and deduplicated", []string{"TMUX_PANE=1", "CLAUDECODE=1", "TMUX_PANE=2", "AI_AGENT=x"}, []string{"AI_AGENT", "CLAUDECODE", "TMUX_PANE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := deskRunRefusedKeys(tc.env); !slices.Equal(got, tc.want) {
				t.Errorf("deskRunRefusedKeys(%q) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

// The whole refusal set, pinned against one fixed environment: a change to
// the hc scrub list (exec.IsLauncherSessionHandle) or to the desk's own keys
// shows up here as a diff, not as a silent widening or narrowing.
func TestDeskRunRefusedKeys_WholeSet(t *testing.T) {
	env := []string{
		"AI_AGENT=", "CLAUDECODE=", "CLAUDE_CODE_ENTRYPOINT=", "CLAUDE_CODE_SESSION_ID=", "CLAUDE_DESK_DIR=",
		"CMUX_PANEL_ID=", "CMUX_SURFACE_ID=", "CMUX_TAB_ID=", "CMUX_TERMINAL_LIFECYCLE_ID=", "CMUX_WORKSPACE_ID=",
		"CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS=", "CODEX_CI=",
		"CODEX_MANAGED_BY_BUN=", "CODEX_MANAGED_BY_NPM=", "CODEX_MANAGED_BY_PNPM=", "CODEX_MANAGED_BY_VITE_PLUS=",
		"CODEX_MANAGED_PACKAGE_ROOT=", "CODEX_PERMISSION_PROFILE=",
		"CODEX_SANDBOX=", "CODEX_SANDBOX_NETWORK_DISABLED=", "CODEX_SESSION_ID=", "CODEX_THREAD_ID=",
		"CODEX_TOOL_CALL_ID=", "CODEX_VERSION=",
		"FORGECTL_DESK_ITEM=", "FORGECTL_DRAIN_WORKER=", "FORGECTL_INBOX=", "FORGECTL_LEDGER=", "FORGECTL_WORKER=",
		"HC_SCOPE=", "HC_TERMINAL_ID=", "HC_TERMINAL_SOCKET=",
		"HERDR_ACTIVE_PANE_CWD=", "HERDR_ACTIVE_PANE_ID=", "HERDR_ACTIVE_TAB_ID=", "HERDR_ACTIVE_WORKSPACE_ID=",
		"HERDR_PANE_ID=", "HERDR_TAB_ID=", "HERDR_WORKSPACE_ID=",
		"PI_CODING_AGENT=", "PI_SESSION_ID=", "TMUX_PANE=",
		// Not refused: configuration, the desk's own directory, a multiplexer
		// session that names no pane, and ordinary variables.
		"CLAUDE_CONFIG_DIR=", "CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_USE_VERTEX=",
		"CLAUDE_CODE_SKIP_BEDROCK_AUTH=", "CLAUDE_CODE_SKIP_VERTEX_AUTH=",
		"DESK_DIR=", "HC_SESSION=", "HERDR_ENV=", "TMUX=", "FORGECTL_SURFACE_PANE=", "CODEX_HOME=", "PI_HOME=",
		"HOME=", "OSC7577_TOKEN=", "PATH=", "SSH_AUTH_SOCK=", "TERM=",
	}
	want := []string{
		"AI_AGENT", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_DESK_DIR",
		"CMUX_PANEL_ID", "CMUX_SURFACE_ID", "CMUX_TAB_ID", "CMUX_TERMINAL_LIFECYCLE_ID", "CMUX_WORKSPACE_ID",
		"CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS", "CODEX_CI",
		"CODEX_MANAGED_BY_BUN", "CODEX_MANAGED_BY_NPM", "CODEX_MANAGED_BY_PNPM", "CODEX_MANAGED_BY_VITE_PLUS",
		"CODEX_MANAGED_PACKAGE_ROOT", "CODEX_PERMISSION_PROFILE",
		"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_SESSION_ID", "CODEX_THREAD_ID",
		"CODEX_TOOL_CALL_ID", "CODEX_VERSION",
		"FORGECTL_DESK_ITEM", "FORGECTL_DRAIN_WORKER", "FORGECTL_INBOX", "FORGECTL_LEDGER", "FORGECTL_WORKER",
		"HC_SCOPE", "HC_TERMINAL_ID", "HC_TERMINAL_SOCKET",
		"HERDR_ACTIVE_PANE_CWD", "HERDR_ACTIVE_PANE_ID", "HERDR_ACTIVE_TAB_ID", "HERDR_ACTIVE_WORKSPACE_ID",
		"HERDR_PANE_ID", "HERDR_TAB_ID", "HERDR_WORKSPACE_ID", "OSC7577_TOKEN",
		"PI_CODING_AGENT", "PI_SESSION_ID", "TMUX_PANE",
	}
	if got := deskRunRefusedKeys(env); !slices.Equal(got, want) {
		t.Errorf("refusal set changed:\n got %q\nwant %q", got, want)
	}
}

// A refused environment exits 4 before anything else: nothing is claimed,
// and a usage error (no --sha, a bad --sha, no name, an unknown flag) does
// not get to say 2 first.
func TestDeskRun_RefusesAgentEnvironments(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "mine.sh", "true\n")
	pending := filepath.Join(dir, desk.DirPending, name+".sh")
	for _, key := range []string{
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_DESK_DIR", "HC_TERMINAL_ID", "HC_SCOPE", "TMUX_PANE",
		"HERDR_PANE_ID", "FORGECTL_WORKER", "FORGECTL_DESK_ITEM", "AI_AGENT", "PI_CODING_AGENT", "PI_SESSION_ID",
		"CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED",
		"CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "CODEX_VERSION", "CODEX_CI", "CODEX_MANAGED_BY_NPM",
	} {
		for _, args := range [][]string{
			{"run", name, "--sha", sha},
			{"run", name},
			{"run", name, "--sha", "abc"},
			{"run"},
			{"run", name, "--sha", sha, "--forgectl-bogus"},
		} {
			t.Run(key+"/"+strings.Join(args[1:], " "), func(t *testing.T) {
				stubDeskEnviron(t, "PATH=/bin", key+"=")
				_, stderr, err := deskRun(t, deskDeps(), args...)
				wantExit(t, err, exitRefused)
				msg := stderr
				if err != nil {
					msg += err.Error()
				}
				if !strings.Contains(msg, key) {
					t.Errorf("refusal %q does not name %s", msg, key)
				}
				if _, statErr := os.Stat(pending); statErr != nil {
					t.Errorf("item left pending/: %v", statErr)
				}
			})
		}
	}
}

// The refusal names every matched key, sorted, and never a value; under
// --json it is one stderr object with code refused and refused_keys.
func TestDeskRun_RefusalNamesKeysNeverValues(t *testing.T) {
	newDeskDir(t)
	name, sha := queueItem(t, "mine.sh", "true\n")
	const sentinel = "SENTINEL-c0ffee-value"
	keys := []string{"TMUX_PANE", "CLAUDECODE", "HC_SCOPE", "FORGECTL_DESK_ITEM", "AI_AGENT"}
	env := []string{"PATH=/bin", "SAFE_VAR=" + sentinel}
	for _, k := range keys {
		env = append(env, k+"="+sentinel)
	}
	stubDeskEnviron(t, env...)
	sorted := slices.Sorted(slices.Values(keys))

	stdout, stderr, err := deskRun(t, deskDeps(), "run", name, "--sha", sha)
	wantExit(t, err, exitRefused)
	text := stdout + stderr + err.Error()
	if strings.Contains(text, sentinel) {
		t.Errorf("a value reached the output: %q", text)
	}
	if want := "found: " + strings.Join(sorted, ", "); !strings.Contains(err.Error(), want) {
		t.Errorf("message %q lacks %q", err.Error(), want)
	}
	for _, phrase := range []string{"do not retry", "operator"} {
		if !strings.Contains(err.Error(), phrase) {
			t.Errorf("message %q lacks %q", err.Error(), phrase)
		}
	}

	for _, args := range [][]string{
		{"run", name, "--sha", sha, "--json"},
		{"run", name, "--json", "--forgectl-bogus"},
	} {
		prev := jsonOSArgs
		jsonOSArgs = func() []string { return args }
		stdout, stderr, err = deskRun(t, deskDeps(), args...)
		jsonOSArgs = prev
		wantExit(t, err, exitRefused)
		if stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", args, stdout)
		}
		if strings.Contains(stderr+err.Error(), sentinel) {
			t.Errorf("%v: a value reached the output: %q", args, stderr)
		}
		var obj struct {
			Error       string   `json:"error"`
			Code        string   `json:"code"`
			Path        *string  `json:"path"`
			RefusedKeys []string `json:"refused_keys"`
		}
		// The bare desk command has no root to silence cobra's own "Error:"
		// line after a silent error; the object is the first line.
		first, _, _ := strings.Cut(stderr, "\n")
		if jerr := json.Unmarshal([]byte(first), &obj); jerr != nil {
			t.Fatalf("%v: stderr is not one JSON object: %v\n%s", args, jerr, stderr)
		}
		if obj.Code != jsonCodeRefused || obj.Path == nil || !slices.Equal(obj.RefusedKeys, sorted) {
			t.Errorf("%v: object = %+v, want code %q, a path and refused_keys %q", args, obj, jsonCodeRefused, sorted)
		}
	}
}

// Through the production tree and fang: the usage classifier and the --json
// wrappers keep the refusal's 4 and its one object, for a run and for an
// unknown flag.
func TestDeskRun_RefusalThroughTheProductionTree(t *testing.T) {
	isolateJSONContractEnv(t)
	stubDeskEnviron(t, "CLAUDECODE=1", "HC_TERMINAL_ID=t")
	sha := strings.Repeat("a", 64)
	for _, args := range [][]string{
		{"desk", "run", "01-x", "--sha", sha, "--json"},
		{"desk", "run", "--json", "--forgectl-bogus"},
		{"desk", "run", "--json"},
	} {
		stdout, stderr, err := runJSONThroughFang(t, productionJSONRoot(&exec.FakeRunner{}), args...)
		wantExit(t, err, exitRefused)
		if stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", args, stdout)
		}
		obj := decodeOneStderrObject(t, stderr)
		if obj["code"] != jsonCodeRefused {
			t.Errorf("%v: code = %v, want %q", args, obj["code"], jsonCodeRefused)
		}
	}
	_, stderr, err := runJSONThroughFang(t, productionJSONRoot(&exec.FakeRunner{}), "desk", "run", "01-x", "--forgectl-bogus")
	wantExit(t, err, exitRefused)
	for _, k := range []string{"CLAUDECODE", "HC_TERMINAL_ID"} {
		if !strings.Contains(stderr, k) {
			t.Errorf("text refusal %q does not name %s", stderr, k)
		}
	}
}

func TestDeskRun_UsageErrors(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "mine.sh", "true\n")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no sha", []string{"run", name}},
		{"short sha", []string{"run", name, "--sha", sha[:12]}},
		{"upper sha", []string{"run", name, "--sha", strings.ToUpper(sha)}},
		{"bad name", []string{"run", "not a name", "--sha", sha}},
		{"no name", []string{"run", "--sha", sha}},
		{"two names", []string{"run", name, name, "--sha", sha}},
		{"negative deadline", []string{"run", name, "--sha", sha, "--deadline", "-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := deskRun(t, deskDeps(), tc.args...)
			wantExit(t, err, deskExitUsage)
		})
	}
	if _, err := os.Stat(filepath.Join(dir, desk.DirPending, name+".sh")); err != nil {
		t.Errorf("item left pending/: %v", err)
	}

	// A directory that is not a desk is a usage error and is never created.
	absent := filepath.Join(t.TempDir(), "absent")
	for _, notDesk := range []string{absent, t.TempDir()} {
		_, _, err := deskRun(t, deskDeps(), "run", name, "--sha", sha, "--dir", notDesk)
		wantExit(t, err, deskExitUsage)
		entries, _ := os.ReadDir(notDesk)
		if len(entries) != 0 {
			t.Errorf("%s: desk run created %v", notDesk, entries)
		}
	}
	if _, err := os.Stat(absent); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("absent dir: %v", err)
	}
}

func TestDeskRun_HelpNamesAgentsAndRuns(t *testing.T) {
	newDeskDir(t)
	stdout, _, err := deskRun(t, deskDeps(), "run", "--help")
	wantExit(t, err, 0)
	first, _, _ := strings.Cut(strings.TrimSpace(stdout), "\n")
	if !strings.Contains(strings.ToLower(first), "agent") || !strings.Contains(first, "desk runs") {
		t.Errorf("help's first line %q must name agents and desk runs", first)
	}
	cmd, _, err := newDeskCmd(deskDeps()).Find([]string{"run"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd.Short, "agents") || !strings.Contains(cmd.Short, "desk runs") {
		t.Errorf("Short %q must name agents and desk runs", cmd.Short)
	}
}

// deskRunHarness runs the forgectl binary TestMain built as a child process,
// with an environment built from scratch: HOME and DESK_DIR under one
// t.TempDir, a fixed PATH, nothing inherited. A real run needs the
// supervisor, which re-executes the binary, so these tests cannot run in
// process; and building the environment from nothing makes a run inside an
// agent session or a multiplexer pane behave as it does in CI, and keeps every
// test away from the operator's real desk and real herdr.
type deskRunHarness struct {
	t                   *testing.T
	base, home, deskDir string
	// stubBin holds osascript and terminal-notifier stubs that append their
	// argv to notifyLog instead of posting: the child's PATH puts it first,
	// so a desk add raises its macOS signal through the stub and the
	// developer's screen gets no banner (and no Script Editor one).
	stubBin, notifyLog string
}

func newDeskRunHarness(t *testing.T) *deskRunHarness {
	t.Helper()
	if builtBinPath == "" {
		t.Fatal("TestMain built no forgectl binary")
	}
	base := t.TempDir()
	h := &deskRunHarness{t: t, base: base, home: filepath.Join(base, "home"), deskDir: filepath.Join(base, "desk"), stubBin: filepath.Join(base, "notify-bin"), notifyLog: filepath.Join(base, "notify.log")}
	if err := os.MkdirAll(h.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.stubBin, 0o700); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\nprintf '%s %s\\n' \"$(basename \"$0\")\" \"$*\" >> '" + h.notifyLog + "'\n"
	for _, name := range []string{"osascript", "terminal-notifier"} {
		if err := os.WriteFile(filepath.Join(h.stubBin, name), []byte(stub), 0o700); err != nil { //nolint:gosec // G306: an executable stub in the test's temp dir
			t.Fatal(err)
		}
	}
	return h
}

func (h *deskRunHarness) env(extra ...string) []string {
	h.t.Helper()
	env := append([]string{"HOME=" + h.home, "DESK_DIR=" + h.deskDir, "PATH=" + h.stubBin + ":/usr/bin:/bin", "LANG=C"}, extra...)
	// The harness's own guard: the child's desk must be this test's.
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DESK_DIR="); ok {
			rel, err := filepath.Rel(h.base, v)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
				h.t.Fatalf("child DESK_DIR %q is not under the test's temp dir %q", v, h.base)
			}
		}
	}
	return env
}

// exec runs the binary with args and extra variables; it returns stdout,
// stderr and the exit code.
func (h *deskRunHarness) exec(extra []string, args ...string) (stdout, stderr string, code int) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 2*time.Minute)
	defer cancel()
	cmd := osexec.CommandContext(ctx, builtBinPath, args...) //nolint:gosec // G204: the binary this test run built
	cmd.Env = h.env(extra...)
	cmd.Dir = h.home
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var ee *osexec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		h.t.Fatalf("run %v: %v", args, err)
	}
	return out.String(), errOut.String(), code
}

// add queues body as file and returns its name and hash.
func (h *deskRunHarness) add(file, body string, flags ...string) (name, sha string) {
	h.t.Helper()
	p := filepath.Join(h.base, file)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
	args := append([]string{"desk", "add", p, "--what", "a test item", "--why", "a test", "--json", "--allow-duplicate"}, flags...)
	out, errOut, code := h.exec(nil, args...)
	if code != 0 {
		h.t.Fatalf("add: exit %d: %s", code, errOut)
	}
	var a deskAddJSON
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		h.t.Fatalf("add --json: %v\n%s", err, out)
	}
	return a.Name, a.SHA256
}

// deskRunVerdict is `desk run --json`'s stdout, detail kept raw for null checks.
type deskRunVerdict struct {
	Outcome   string          `json:"outcome"`
	RC        *int            `json:"rc"`
	Resume    string          `json:"resume"`
	RawDetail json.RawMessage `json:"detail"`
	Detail    deskDetailJSON  `json:"-"`
}

// run is `desk run NAME --sha SHA --json` plus args, with extra variables.
func (h *deskRunHarness) run(extra []string, name, sha string, args ...string) (deskRunVerdict, string, int) {
	h.t.Helper()
	out, errOut, code := h.exec(extra, append([]string{"desk", "run", name, "--sha", sha, "--json"}, args...)...)
	var v deskRunVerdict
	if code == exitRefused || code == deskExitUsage {
		return v, errOut, code
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		h.t.Fatalf("desk run --json (exit %d): %v\nstdout %q\nstderr %q", code, err, out, errOut)
	}
	if string(v.RawDetail) != "null" {
		if err := json.Unmarshal(v.RawDetail, &v.Detail); err != nil {
			h.t.Fatalf("detail: %v\n%s", err, v.RawDetail)
		}
	}
	return v, errOut, code
}

func (h *deskRunHarness) inPending(name string) bool {
	h.t.Helper()
	_, err := os.Stat(filepath.Join(h.deskDir, desk.DirPending, name+".sh"))
	return err == nil
}

// status is `desk status NAME --json` from the child binary.
func (h *deskRunHarness) status(name string) deskDetailJSON {
	h.t.Helper()
	out, errOut, code := h.exec(nil, "desk", "status", name, "--json")
	if code != 0 {
		h.t.Fatalf("status: exit %d: %s", code, errOut)
	}
	var d deskDetailJSON
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		h.t.Fatalf("status --json: %v\n%s", err, out)
	}
	return d
}

func wantOutcome(t *testing.T, v deskRunVerdict, stderr string, code int, outcome string, exit int) {
	t.Helper()
	if v.Outcome != outcome || code != exit {
		t.Fatalf("outcome %q exit %d, want %q exit %d; stderr %q", v.Outcome, code, outcome, exit, stderr)
	}
}

func TestDeskRun_FinishedRC0(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("ok.sh", "echo hello-from-the-item\n")
	v, stderr, code := h.run(nil, name, sha, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 0)
	if v.RC == nil || *v.RC != 0 || v.Resume != "" {
		t.Errorf("rc %v resume %q, want 0 and empty", v.RC, v.Resume)
	}
	if v.Detail.Output == nil || !strings.Contains(*v.Detail.Output, "hello-from-the-item") {
		t.Errorf("detail.output = %q", derefString(v.Detail.Output))
	}
	if v.Detail.Script != nil {
		t.Errorf("detail carries the script text")
	}
	if v.Detail.Item.RunBy != desk.RunByCLI {
		t.Errorf("detail.item.run_by = %q, want %q", v.Detail.Item.RunBy, desk.RunByCLI)
	}
	if got := h.status(name).Item.RunBy; got != desk.RunByCLI {
		t.Errorf("desk status run_by = %q, want %q", got, desk.RunByCLI)
	}
}

func TestDeskRun_FinishedRC3(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("three.sh", "exit 3\n")
	v, stderr, code := h.run(nil, name, sha, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 1)
	if v.RC == nil || *v.RC != 3 {
		t.Errorf("rc = %v, want 3", v.RC)
	}
	if v.Detail.Item.ExitCode == nil || *v.Detail.Item.ExitCode != 3 {
		t.Errorf("detail.item.exit_code = %v, want 3", v.Detail.Item.ExitCode)
	}
}

// V11: the item runs with what its caller passes, minus the refused keys.
func TestDeskRun_CallerVariableReachesTheItem(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("env.sh", "echo \"passthru=$FORGECTL_TEST_PASSTHRU\"\n")
	v, stderr, code := h.run([]string{"FORGECTL_TEST_PASSTHRU=x"}, name, sha, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 0)
	if v.Detail.Output == nil || !strings.Contains(*v.Detail.Output, "passthru=x") {
		t.Errorf("detail.output = %q, want passthru=x", derefString(v.Detail.Output))
	}
}

func TestDeskRun_ClaudeDeskDirIsRefused(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("cdd.sh", "true\n")
	_, stderr, code := h.run([]string{"CLAUDE_DESK_DIR=" + h.deskDir}, name, sha)
	if code != exitRefused || !strings.Contains(stderr, "CLAUDE_DESK_DIR") {
		t.Fatalf("exit %d stderr %q, want 4 naming CLAUDE_DESK_DIR", code, stderr)
	}
	if !h.inPending(name) {
		t.Error("item left pending/")
	}
}

func TestDeskRun_WrongSHALeavesTheItemWaiting(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("w.sh", "true\n")
	other := strings.Repeat("0", 64)
	if other == sha {
		other = strings.Repeat("1", 64)
	}
	v, stderr, code := h.run(nil, name, other)
	wantOutcome(t, v, stderr, code, "wrong_sha", 1)
	if v.RC != nil || !h.inPending(name) || v.Detail.Item.State != string(desk.StateWaiting) {
		t.Errorf("rc %v, pending %v, state %q; want null, true, waiting", v.RC, h.inPending(name), v.Detail.Item.State)
	}
}

func TestDeskRun_ChangedBytesAreSkipped(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("c.sh", "true\n")
	f, err := os.OpenFile(filepath.Join(h.deskDir, desk.DirPending, name+".sh"), os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec // G304: a test desk under t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("echo edited\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	v, stderr, code := h.run(nil, name, sha)
	wantOutcome(t, v, stderr, code, "changed", 1)
	if _, err := os.Stat(filepath.Join(h.deskDir, desk.DirSkipped, name+".sh")); err != nil {
		t.Errorf("item not in skipped/: %v", err)
	}
	if v.Detail.Item.SkipReason != desk.SkipChanged {
		t.Errorf("skip_reason = %q, want %q", v.Detail.Item.SkipReason, desk.SkipChanged)
	}
}

func TestDeskRun_TTYItemIsNotRunnable(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("tty.sh", "true\n", "--tty")
	v, stderr, code := h.run(nil, name, sha)
	wantOutcome(t, v, stderr, code, "not_runnable", 1)
	if !h.inPending(name) {
		t.Error("TTY item left pending/")
	}
}

func TestDeskRun_HeldItemIsNotRunnable(t *testing.T) {
	h := newDeskRunHarness(t)
	first, _ := h.add("first.sh", "true\n")
	name, sha := h.add("second.sh", "true\n", "--after", first)
	v, stderr, code := h.run(nil, name, sha)
	wantOutcome(t, v, stderr, code, "not_runnable", 1)
	if !h.inPending(name) {
		t.Error("held item left pending/")
	}
}

func TestDeskRun_NotWaitingAndNotFound(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("once.sh", "true\n")
	v, stderr, code := h.run(nil, name, sha, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 0)
	v, stderr, code = h.run(nil, name, sha)
	wantOutcome(t, v, stderr, code, "not_waiting", 1)
	if v.Detail.Item.State != string(desk.StateDone) {
		t.Errorf("detail.item.state = %q, want done", v.Detail.Item.State)
	}
	v, stderr, code = h.run(nil, "99-nothing", sha)
	wantOutcome(t, v, stderr, code, "not_found", 1)
	if string(v.RawDetail) != "null" {
		t.Errorf("not_found detail = %s, want null", v.RawDetail)
	}
}

// A run whose supervisor cannot start is released as launch-failed.
func TestDeskRun_LaunchFailureIsSkipped(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("lf.sh", "true\n")
	// An item starts in the home directory; a relative HOME fails the launch.
	v, stderr, code := h.run([]string{"HOME=relative-home"}, name, sha)
	wantOutcome(t, v, stderr, code, "skipped", 1)
	if v.Detail.Item.SkipReason != desk.SkipLaunchFailed {
		t.Errorf("skip_reason = %q, want %q", v.Detail.Item.SkipReason, desk.SkipLaunchFailed)
	}
}

func TestDeskRun_DeadlineExits75AndTheRunFinishes(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("slow.sh", "sleep 3\necho slow-done\n")
	v, stderr, code := h.run(nil, name, sha, "--deadline", "1")
	wantOutcome(t, v, stderr, code, "running", deskExitTempFail)
	if v.RC != nil || !strings.HasPrefix(v.Resume, "forgectl desk watch "+name+" --skip ") || !strings.Contains(v.Resume, "--deadline 1") {
		t.Errorf("rc %v resume %q", v.RC, v.Resume)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		d := h.status(name)
		if d.Item.State == string(desk.StateDone) {
			if d.Item.ExitCode == nil || *d.Item.ExitCode != 0 {
				t.Errorf("exit_code = %v, want 0", d.Item.ExitCode)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run never finished; state %q", d.Item.State)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// V8: an item started by desk run cannot start another by name.
func TestDeskRun_NestedRunIsRefused(t *testing.T) {
	h := newDeskRunHarness(t)
	inner, innerSHA := h.add("inner.sh", "echo inner-ran\n")
	quoted, err := shellQuote(builtBinPath)
	if err != nil {
		t.Fatal(err)
	}
	outer, outerSHA := h.add("outer.sh", quoted+" desk run "+inner+" --sha "+innerSHA+" --deadline 30\necho \"inner_rc=$?\"\n")
	v, stderr, code := h.run(nil, outer, outerSHA, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 0)
	if v.Detail.Output == nil || !strings.Contains(*v.Detail.Output, "inner_rc=4") {
		t.Errorf("outer output = %q, want inner_rc=4", derefString(v.Detail.Output))
	}
	if !h.inPending(inner) {
		t.Error("the inner item left pending/")
	}
}

// A launch that failed without releasing leaves the item claimed in running/:
// desk run must not call it skipped (or released), since nothing moved it to
// skipped/.
func TestDeskRun_StillClaimedIsNotReportedSkipped(t *testing.T) {
	dir := newDeskDir(t)
	name, sha := queueItem(t, "claimed.sh", "echo claimed\n")
	if _, err := openTestDesk(t, dir).Claim(name, sha); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	_ = reportDeskRun(cmd, "", name, deskRunResult{outcome: deskRunSkipped, why: "desk run: did not start"}, true)
	var v deskRunVerdict
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("verdict: %v\n%s", err, out.String())
	}
	if v.Outcome != deskRunNotWaiting {
		t.Errorf("outcome %q for an item still claimed in running/, want %q", v.Outcome, deskRunNotWaiting)
	}
}

// Text mode marks output that was cut to the last 64 KiB: an output_cut=
// header line every time, true only when cut, and a stderr note naming the
// log that keeps every byte.
func TestDeskRun_TextMarksCutOutput(t *testing.T) {
	h := newDeskRunHarness(t)
	long, longSHA := h.add("long.sh", "head -c 70000 /dev/zero | tr '\\0' x\necho\necho LAST-LINE\n")
	out, errOut, code := h.exec(nil, "desk", "run", long, "--sha", longSHA, "--deadline", "60")
	if code != 0 {
		t.Fatalf("exit %d; stderr %q", code, errOut)
	}
	if !strings.Contains(out, "\nresume=\noutput_cut=true\n") || !strings.Contains(out, "LAST-LINE") {
		t.Errorf("stdout head %q, want an output_cut=true line and the tail", out[:min(len(out), 80)])
	}
	if !strings.Contains(errOut, "last 64 KiB") || !strings.Contains(errOut, long+".log") {
		t.Errorf("stderr %q, want a note naming the cut and the log", errOut)
	}

	short, shortSHA := h.add("short.sh", "echo SHORT\n")
	out, errOut, code = h.exec(nil, "desk", "run", short, "--sha", shortSHA, "--deadline", "60")
	if code != 0 || !strings.Contains(out, "\noutput_cut=false\n") || strings.Contains(errOut, "last 64 KiB") {
		t.Errorf("short run: exit %d stdout %q stderr %q; want output_cut=false and no note", code, out, errOut)
	}
}

// Text mode prints the log only for a run this call started: pressing Run on
// an item that already finished must not show the earlier run's output as if
// it were this press's result.
func TestDeskRun_NotWaitingPrintsNoEarlierOutput(t *testing.T) {
	h := newDeskRunHarness(t)
	name, sha := h.add("earlier.sh", "echo EARLIER-RUN-OUTPUT\n")
	v, stderr, code := h.run(nil, name, sha, "--deadline", "60")
	wantOutcome(t, v, stderr, code, "finished", 0)
	out, _, code := h.exec(nil, "desk", "run", name, "--sha", sha)
	if code != exitFailed || !strings.Contains(out, "outcome=not_waiting") {
		t.Fatalf("exit %d, stdout %q; want 1 and outcome=not_waiting", code, out)
	}
	if strings.Contains(out, "EARLIER-RUN-OUTPUT") {
		t.Errorf("not_waiting printed the earlier run's output: %q", out)
	}
}

// TestDeskRunHarness_NotificationsGoToTheStub pins the harness's mock: a desk
// add through the built binary raises its macOS signal, and it reaches the
// stub terminal-notifier on the child's PATH, not a real sender. Without the
// stub the child's PATH (/usr/bin:/bin) hid terminal-notifier, and osascript
// posted a real Script Editor banner for every desk test.
func TestDeskRunHarness_NotificationsGoToTheStub(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS signal posts only on darwin; elsewhere Notify spawns nothing")
	}
	h := newDeskRunHarness(t)
	// signalTimeout gives terminal-notifier about a second. On a busy machine
	// the stub can be killed before it writes its line, and osascript then
	// posts instead, so one slow add proves nothing: only a run of them does.
	const attempts = 10
	var got string
	for range attempts {
		h.add("stub-check.sh", "#!/bin/sh\necho hi\n")
		b, err := os.ReadFile(h.notifyLog)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		got = string(b)
		if strings.HasPrefix(got, "terminal-notifier ") && !strings.Contains(got, "osascript ") {
			return
		}
		if err := os.RemoveAll(h.notifyLog); err != nil {
			t.Fatal(err)
		}
	}
	t.Errorf("after %d desk adds the last stub log = %q, want terminal-notifier only", attempts, got)
}
