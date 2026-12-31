package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/resume"
)

// pinCwd restores the process working directory, which resumeSession changes
// on its way to the exec.
func pinCwd(t *testing.T) {
	t.Helper()
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(before) }) //nolint:errcheck // best-effort restore
}

func usageResumeConfig(enabled bool) config.Config {
	return config.Config{Launch: config.LaunchConfig{
		Defaults:   config.LaunchDefaults{Harness: "claude", Model: "opus"},
		UsageStats: enabled,
	}}
}

func deadSession(t *testing.T) resume.Session {
	t.Helper()
	return resume.Session{
		ID:         "aaaaaaaa-0000-0000-0000-00000000000f",
		Name:       "lone-anvil",
		Repo:       "cc",
		Branch:     "main",
		Cwd:        t.TempDir(),
		LastActive: time.Now(),
	}
}

func TestResumeSession_ResumeAndForkRecordExactlyOnceBeforeExec(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fork     bool
		wantMode string
	}{
		{"continue", false, launch.UsageSessionResume},
		{"fork", true, launch.UsageSessionFork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeClaudeBin(t)
			pinResumePaths(t)
			pinCwd(t)
			probe := installUsageProbe(t)
			session := deadSession(t)

			cmd, _, _ := newTestCmd()
			if err := resumeSession(cmd, usageResumeConfig(true), nil, session, tc.fork, false); err != nil {
				t.Fatalf("resumeSession: %v", err)
			}
			if len(probe.events) != 1 || probe.execs != 1 {
				t.Fatalf("recorded %d event(s) and execed %d time(s), want exactly one of each",
					len(probe.events), probe.execs)
			}
			ev := probe.events[0]
			if ev.SessionMode != tc.wantMode || ev.Posture != launch.UsagePostureDefault {
				t.Fatalf("classification = %s/%s, want %s/default", ev.SessionMode, ev.Posture, tc.wantMode)
			}
			if ev.Harness != "claude" {
				t.Fatalf("harness = %q; forgectl resume is Claude-only", ev.Harness)
			}
			// The session id and its working directory are exactly the values
			// a resume knows and a row must never carry.
			row, err := launch.EncodeUsageEvent(ev)
			if err != nil {
				t.Fatalf("EncodeUsageEvent: %v", err)
			}
			for _, secret := range []string{session.ID, session.Cwd, session.Name, session.Repo} {
				if strings.Contains(string(row), secret) {
					t.Fatalf("resume row leaked %q: %s", secret, row)
				}
			}
		})
	}
}

func TestResumeSession_DryRunAndBlockersRecordZero(t *testing.T) {
	t.Run("dry run", func(t *testing.T) {
		fakeClaudeBin(t)
		pinResumePaths(t)
		pinCwd(t)
		probe := installUsageProbe(t)
		cmd, _, _ := newTestCmd()
		if err := resumeSession(cmd, usageResumeConfig(true), nil, deadSession(t), false, true); err != nil {
			t.Fatalf("dry-run resumeSession: %v", err)
		}
		if len(probe.events) != 0 || probe.execs != 0 {
			t.Fatalf("a dry run recorded %d event(s) and execed %d time(s), want none",
				len(probe.events), probe.execs)
		}
	})

	t.Run("missing working directory", func(t *testing.T) {
		fakeClaudeBin(t)
		pinResumePaths(t)
		pinCwd(t)
		probe := installUsageProbe(t)
		session := deadSession(t)
		session.Cwd = ""
		cmd, _, _ := newTestCmd()
		if err := resumeSession(cmd, usageResumeConfig(true), nil, session, false, false); err == nil {
			t.Fatal("resumeSession accepted a session with no recorded cwd")
		}
		if len(probe.events) != 0 || probe.execs != 0 {
			t.Fatalf("a refused resume recorded %d event(s) and execed %d time(s), want none",
				len(probe.events), probe.execs)
		}
	})

	t.Run("live session without fork", func(t *testing.T) {
		fakeClaudeBin(t)
		pinResumePaths(t)
		pinCwd(t)
		probe := installUsageProbe(t)
		session := deadSession(t)
		session.Live = true
		session.Pid = os.Getpid()
		cmd, _, _ := newTestCmd()
		if err := resumeSession(cmd, usageResumeConfig(true), nil, session, false, false); err == nil {
			t.Fatal("resumeSession continued a live session")
		}
		if len(probe.events) != 0 || probe.execs != 0 {
			t.Fatalf("a refused resume recorded %d event(s) and execed %d time(s), want none",
				len(probe.events), probe.execs)
		}
	})
}

// TestResumeSession_StdoutTerminalDecidesAllowDanger is the resume half of
// forgectl#899. `forgectl resume` execs claude onto the same stdout, so off a
// terminal the resumed session is not interactive and the profile's
// allow_danger (the built-in default, true) must not reach it. On a terminal
// it still does, and the rest of ResumeArgs stays either way.
//
// Mutations that turn it red: drop the launchStdoutIsTerminal check in
// resumeSession (the piped row regains the flag), or clear AllowDanger
// unconditionally (the terminal row loses it).
func TestResumeSession_StdoutTerminalDecidesAllowDanger(t *testing.T) {
	const danger = "--allow-dangerously-skip-permissions"
	for _, terminal := range []bool{true, false} {
		t.Run(fmt.Sprintf("terminal=%t", terminal), func(t *testing.T) {
			fakeClaudeBin(t)
			pinResumePaths(t)
			pinCwd(t)
			got := pinLaunchStdoutTerminal(t, terminal)
			session := deadSession(t)

			cmd, _, _ := newTestCmd()
			if err := resumeSession(cmd, usageResumeConfig(false), nil, session, false, false); err != nil {
				t.Fatalf("resumeSession: %v", err)
			}
			if len(*got) == 0 {
				t.Fatal("resumeSession never reached the exec seam")
			}
			if has := slices.Contains(*got, danger); has != terminal {
				t.Errorf("argv %q: contains %s = %t, want %t", *got, danger, has, terminal)
			}
			for _, keep := range []string{"--permission-mode", "--model", "--resume", session.ID} {
				if !slices.Contains(*got, keep) {
					t.Errorf("argv %q lost %s; only the danger flag may be withheld", *got, keep)
				}
			}
		})
	}
}

// TestResumeSession_KeepPermissionMode drives --keep-permission-mode from a
// transcript on disk to the argv handed to exec (forgectl#1332). Without the
// flag the posture's mode applies whatever the transcript says, which is what
// a manual `forgectl resume` keeps.
func TestResumeSession_KeepPermissionMode(t *testing.T) {
	cases := []struct {
		name       string
		keep       bool
		terminal   bool
		transcript string // "" writes no transcript
		wantMode   string
		noteHas    string
	}{
		{"manual resume keeps the posture", false, true, `{"type":"permission-mode","permissionMode":"bypassPermissions"}`, "plan", ""},
		{"carries acceptEdits", true, true, `{"type":"permission-mode","permissionMode":"acceptEdits"}`, "acceptEdits", "last permission mode, acceptEdits"},
		{"carries bypass on a terminal", true, true, `{"type":"user","permissionMode":"bypassPermissions"}`, "bypassPermissions", "last permission mode, bypassPermissions"},
		{"no bypass off a terminal", true, false, `{"type":"user","permissionMode":"bypassPermissions"}`, "plan", "cannot reach"},
		{"no transcript", true, true, "", "plan", "no permission mode recorded"},
		{"injection refused", true, true, `{"type":"user","permissionMode":"plan --dangerously-skip-permissions"}`, "plan", "not one forgectl knows"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeClaudeBin(t)
			paths := pinResumePaths(t)
			pinCwd(t)
			got := pinLaunchStdoutTerminal(t, tc.terminal)
			s := deadSession(t)
			if tc.transcript != "" {
				dir := filepath.Join(paths.ClaudeHome, "projects", claudeproject.Slug(s.Cwd))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, s.ID+".jsonl"), []byte(tc.transcript+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd, _, errOut := newTestCmd()
			if err := resumeSessionWith(cmd, usageResumeConfig(false), nil, s, resumeFlags{keepMode: tc.keep}); err != nil {
				t.Fatalf("resumeSessionWith: %v", err)
			}
			args := *got
			if len(args) < 2 || args[0] != "--permission-mode" || args[1] != tc.wantMode {
				t.Fatalf("argv = %q, want --permission-mode %s first", args, tc.wantMode)
			}
			for _, a := range args {
				if a == "--dangerously-skip-permissions" {
					t.Fatalf("argv carries transcript text: %q", args)
				}
			}
			if tc.noteHas != "" && !strings.Contains(errOut.String(), tc.noteHas) {
				t.Errorf("stderr = %q, want it to contain %q", errOut.String(), tc.noteHas)
			}
			if !tc.keep && strings.Contains(errOut.String(), "permission mode") {
				t.Errorf("a resume without the flag printed a mode note: %q", errOut.String())
			}
		})
	}
}

// TestResumeSession_CodeMode drives Code Mode from a transcript on disk to the
// env handed to exec and to the --dry-run report (forgectl#1534). Claude Code
// refuses to resume a session started in Code Mode without
// CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1; a session that never used it must not
// get the variable.
func TestResumeSession_CodeMode(t *testing.T) {
	const on = `{"type":"repl-mode","replMode":true,"sessionId":"SID"}`
	cases := []struct {
		name       string
		transcript string // "" writes no transcript; SID stands for the session id
		// profileOff sets the variable to "0" in the launch profile's Env,
		// which must not win over a Code Mode transcript either.
		profileOff bool
		fork       bool
		want       bool
	}{
		{"code mode session", on, false, false, true},
		{"left code mode", on + "\n" + `{"type":"repl-mode","replMode":false,"sessionId":"SID"}`, false, false, false},
		{"ordinary session", `{"type":"permission-mode","permissionMode":"plan","sessionId":"SID"}`, false, false, false},
		{"no transcript", "", false, false, false},
		{"profile env off is overridden", on, true, false, true},
		{"profile env off stays for an ordinary session", "", true, false, false},
		{"fork of a code mode session", on, false, true, true},
	}
	const wantVar = resume.CodeModeEnv + "=1"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeClaudeBin(t)
			paths := pinResumePaths(t)
			pinCwd(t)
			pinLaunchStdoutTerminal(t, true)
			// An inherited off value must not survive into a Code Mode resume.
			t.Setenv(resume.CodeModeEnv, "0")
			var gotEnv []string
			prevExec := execHarness
			execHarness = func(_, _ string, _ []string, env []string) error {
				gotEnv = append([]string(nil), env...)
				return nil
			}
			t.Cleanup(func() { execHarness = prevExec })

			s := deadSession(t)
			if tc.transcript != "" {
				dir := filepath.Join(paths.ClaudeHome, "projects", claudeproject.Slug(s.Cwd))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				body := strings.ReplaceAll(tc.transcript, "SID", s.ID)
				if err := os.WriteFile(filepath.Join(dir, s.ID+".jsonl"), []byte(body+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			cfg := usageResumeConfig(false)
			if tc.profileOff {
				cfg.Launch.Defaults.Env = map[string]string{resume.CodeModeEnv: "0"}
			}
			dry, out, _ := newTestCmd()
			if err := resumeSessionWith(dry, cfg, nil, s, resumeFlags{dryRun: true, fork: tc.fork}); err != nil {
				t.Fatalf("dry run: %v", err)
			}
			if got := strings.Contains(out.String(), "env     "+wantVar); got != tc.want {
				t.Errorf("dry-run shows %s = %t, want %t:\n%s", wantVar, got, tc.want, out.String())
			}

			cmd, _, errOut := newTestCmd()
			if err := resumeSessionWith(cmd, cfg, nil, s, resumeFlags{fork: tc.fork}); err != nil {
				t.Fatalf("resumeSessionWith: %v", err)
			}
			if got := slices.Contains(gotEnv, wantVar); got != tc.want {
				t.Errorf("exec env carries %s = %t, want %t", wantVar, got, tc.want)
			}
			if tc.want && slices.Contains(gotEnv, resume.CodeModeEnv+"=0") {
				t.Error("exec env kept the inherited off value beside the on one")
			}
			// Without Code Mode, resume leaves the variable alone, so the
			// profile's own off value still reaches claude.
			if tc.profileOff && !tc.want && !slices.Contains(gotEnv, resume.CodeModeEnv+"=0") {
				t.Errorf("exec env lost the profile's %s=0", resume.CodeModeEnv)
			}
			if got := strings.Contains(errOut.String(), "Code Mode"); got != tc.want {
				t.Errorf("stderr mentions Code Mode = %t, want %t: %q", got, tc.want, errOut.String())
			}
		})
	}
}

// TestResumeSession_CodeModeByHand: when the transcript records no Code Mode
// (detection missed), an operator's own CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1
// reaches claude untouched. Resume only ever sets the variable on.
func TestResumeSession_CodeModeByHand(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	pinLaunchStdoutTerminal(t, true)
	t.Setenv(resume.CodeModeEnv, "1")
	var gotEnv []string
	prevExec := execHarness
	execHarness = func(_, _ string, _ []string, env []string) error {
		gotEnv = append([]string(nil), env...)
		return nil
	}
	t.Cleanup(func() { execHarness = prevExec })

	cmd, _, _ := newTestCmd()
	if err := resumeSessionWith(cmd, usageResumeConfig(false), nil, deadSession(t), resumeFlags{}); err != nil {
		t.Fatalf("resumeSessionWith: %v", err)
	}
	if !slices.Contains(gotEnv, resume.CodeModeEnv+"=1") {
		t.Errorf("exec env lost the operator's %s=1", resume.CodeModeEnv)
	}
}

// TestResumeSession_ProfileProxyOverridesBothInjectedSpellings pins that a
// resume layers the profile env the way a launch does: a profile that sets
// HTTPS_PROXY in one spelling replaces both injected spellings, so the
// injected https_proxy does not stay in charge (forgectl#1701).
func TestResumeSession_ProfileProxyOverridesBothInjectedSpellings(t *testing.T) {
	fakeClaudeBin(t)
	pinResumePaths(t)
	pinCwd(t)
	pinLaunchStdoutTerminal(t, true)
	var gotEnv []string
	prevExec := execHarness
	execHarness = func(_, _ string, _ []string, env []string) error {
		gotEnv = append([]string(nil), env...)
		return nil
	}
	t.Cleanup(func() { execHarness = prevExec })

	cfg := usageResumeConfig(false)
	cfg.Proxy = config.ProxyConfig{
		Profiles:      map[string]config.ProxyProfile{"work": {HTTPSProxy: "http://injected.example:8080", NoProxy: "localhost,127.0.0.1"}},
		LaunchProfile: "work",
	}
	cfg.Launch.Defaults.Env = map[string]string{"HTTPS_PROXY": "http://profile.example:3128"}

	cmd, _, _ := newTestCmd()
	if err := resumeSessionWith(cmd, cfg, nil, deadSession(t), resumeFlags{}); err != nil {
		t.Fatalf("resumeSessionWith: %v", err)
	}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		want := name + "=http://profile.example:3128"
		if !slices.Contains(gotEnv, want) {
			t.Errorf("exec env lacks %s; the injected value stayed in charge", want)
		}
	}
	for _, kv := range gotEnv {
		if strings.Contains(kv, "injected.example") {
			t.Errorf("exec env kept the injected proxy: %s", kv)
		}
	}
}
