package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
)

const testDangerFlag = "--allow-dangerously-skip-permissions"

// noDangerProbe runs launchExec on a terminal with allow_danger set as given,
// with the exec seam stubbed, and returns the argv it would exec and what it
// wrote to stdout and stderr.
func noDangerProbe(t *testing.T, allowDanger bool, args []string) (argv []string, out string, err error) {
	t.Helper()
	t.Chdir(t.TempDir())
	prevExec, prevTTY := execHarness, launchStdoutIsTerminal
	execHarness = func(_, _ string, a, _ []string) error {
		argv = a
		return nil
	}
	launchStdoutIsTerminal = func() bool { return true }
	t.Cleanup(func() { execHarness, launchStdoutIsTerminal = prevExec, prevTTY })

	cfg := usageConfig(t, "claude", false)
	cfg.Launch.Defaults.PermissionMode = "plan"
	cfg.Launch.Defaults.AllowDanger = &allowDanger
	out = captureStdio(t, func() { err = launchExec(nil, cfg, args) })
	return argv, out, err
}

// TestLaunchExec_NoDanger is CAM-2422 at the CLI: the --no-danger flag and the
// FORGECTL_LAUNCH_NO_DANGER variable each drop the bypass flag a config with
// allow_danger would add, an unreadable variable value counts as on (with a
// warning), an explicit false leaves the config in charge, and with
// allow_danger off nothing changes.
//
// Staged breaks: dropping `NoDanger: noDanger` from launchExec's request turned
// every "on" row red; making noDangerFromEnv's default case return false turned
// the "invalid value" row red; dropping the --no-danger case from
// consumeLaunchFlags turned the flag row red (the flag reached claude).
func TestLaunchExec_NoDanger(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allow      bool
		env        string // "" leaves FORGECTL_LAUNCH_NO_DANGER unset
		args       []string
		wantDanger bool
		wantWarn   bool
	}{
		{"config on, no switch", true, "", nil, true, false},
		{"config on, flag", true, "", []string{"--no-danger"}, false, false},
		{"config on, flag before --", true, "", []string{"--no-danger", "--", "task"}, false, false},
		{"config on, env 1", true, "1", nil, false, false},
		{"config on, env true", true, "TRUE", nil, false, false},
		{"config on, env invalid", true, "maybe", nil, false, true},
		{"config on, env false", true, "0", nil, true, false},
		{"config off, flag", false, "", []string{"--no-danger"}, false, false},
		{"config off, env 1", false, "1", nil, false, false},
		{"config off, env invalid", false, "maybe", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv(noDangerEnv, tc.env)
			} else {
				t.Setenv(noDangerEnv, "")
			}
			argv, out, err := noDangerProbe(t, tc.allow, tc.args)
			if err != nil {
				t.Fatalf("launchExec: %v", err)
			}
			if got := slices.Contains(argv, testDangerFlag); got != tc.wantDanger {
				t.Errorf("argv %q: has %s = %t, want %t", argv, testDangerFlag, got, tc.wantDanger)
			}
			if slices.Contains(argv, noDangerFlag) {
				t.Errorf("argv %q carries forgectl's own %s", argv, noDangerFlag)
			}
			if got := strings.Contains(out, noDangerEnv+"="); got != tc.wantWarn {
				t.Errorf("stderr %q: warning = %t, want %t", out, got, tc.wantWarn)
			}
		})
	}
}

// TestLaunchExec_NoDangerConfigOffIsUnchanged pins that the switch never adds:
// with allow_danger off, the argv with --no-danger equals the argv without it.
func TestLaunchExec_NoDangerConfigOffIsUnchanged(t *testing.T) {
	t.Setenv(noDangerEnv, "")
	plain, _, err := noDangerProbe(t, false, []string{"task"})
	if err != nil {
		t.Fatal(err)
	}
	off, _, err := noDangerProbe(t, false, []string{"--no-danger", "task"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plain, off) {
		t.Errorf("argv with --no-danger = %q, want unchanged %q", off, plain)
	}
}

// TestLaunchExec_NoDangerRefusesTypedBypass pins that --no-danger refuses a
// bypass flag typed into the passthrough args rather than handing it on.
func TestLaunchExec_NoDangerRefusesTypedBypass(t *testing.T) {
	t.Setenv(noDangerEnv, "")
	argv, _, err := noDangerProbe(t, true, []string{"--no-danger", "--", "--dangerously-skip-permissions", "task"})
	if err == nil {
		t.Fatalf("launchExec = nil, want a refusal; argv %q", argv)
	}
	if argv != nil {
		t.Errorf("execed %q after a refusal", argv)
	}
}

func TestNoDangerFromEnv(t *testing.T) {
	for _, tc := range []struct {
		val      string
		set      bool
		on, warn bool
	}{
		{"", false, false, false},
		{"", true, false, false},
		{"  ", true, false, false},
		{"1", true, true, false},
		{"yes", true, true, false},
		{"On", true, true, false},
		{"0", true, false, false},
		{"false", true, false, false},
		{"OFF", true, false, false},
		{"2", true, true, true},
		{"nope", true, true, true},
		{"\x1b[31m", true, true, true},
	} {
		on, warn := noDangerFromEnv(func(string) (string, bool) { return tc.val, tc.set })
		if on != tc.on || (warn != "") != tc.warn {
			t.Errorf("noDangerFromEnv(%q, set=%t) = %t, %q; want on=%t warn=%t", tc.val, tc.set, on, warn, tc.on, tc.warn)
		}
		if strings.ContainsRune(warn, 0x1b) {
			t.Errorf("warning %q carries a raw escape", warn)
		}
	}
}

// TestResumeSession_NoDanger is CAM-2422 for `forgectl resume`: the
// --no-danger flag and FORGECTL_LAUNCH_NO_DANGER drop the bypass flag the
// built-in allow_danger (true) adds on a terminal, an unreadable value counts
// as on, --keep-permission-mode cannot carry bypassPermissions back in, and a
// bypassPermissions profile is refused before exec.
//
// Staged breaks: disabling the ApplyNoDanger block in resumeSessionWith turned
// every row but "no switch" and "env false" red; ignoring flags.noDanger
// turned the flag, keep-mode and refusal rows red.
func TestResumeSession_NoDanger(t *testing.T) {
	const transcriptBypass = `{"type":"user","permissionMode":"bypassPermissions"}` //nolint:gosec // G101: a fake transcript line naming a permission mode, not a credential
	for _, tc := range []struct {
		name       string
		env        string
		flags      resumeFlags
		mode       string // profile permission_mode; "" is the built-in plan
		transcript string
		wantDanger bool
		wantMode   string
		wantErr    bool
		wantWarn   bool
	}{
		{name: "no switch", wantDanger: true, wantMode: "plan"},
		{name: "flag", flags: resumeFlags{noDanger: true}, wantMode: "plan"},
		{name: "env 1", env: "1", wantMode: "plan"},
		{name: "env invalid", env: "maybe", wantMode: "plan", wantWarn: true},
		{name: "env false", env: "false", wantDanger: true, wantMode: "plan"},
		{name: "keep mode cannot carry bypass", flags: resumeFlags{noDanger: true, keepMode: true}, transcript: transcriptBypass, wantMode: "plan"},
		{name: "bypass profile refused", flags: resumeFlags{noDanger: true}, mode: "bypassPermissions", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(noDangerEnv, tc.env)
			fakeClaudeBin(t)
			paths := pinResumePaths(t)
			pinCwd(t)
			got := pinLaunchStdoutTerminal(t, true)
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
			cfg := usageResumeConfig(false)
			cfg.Launch.Defaults.PermissionMode = tc.mode
			cmd, _, errOut := newTestCmd()
			err := resumeSessionWith(cmd, cfg, nil, s, tc.flags)
			if tc.wantErr {
				if !errors.Is(err, launch.ErrNoDanger) {
					t.Fatalf("err = %v, want ErrNoDanger", err)
				}
				if len(*got) != 0 {
					t.Fatalf("execed %q after a refusal", *got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resumeSessionWith: %v", err)
			}
			args := *got
			if has := slices.Contains(args, testDangerFlag); has != tc.wantDanger {
				t.Errorf("argv %q: has %s = %t, want %t", args, testDangerFlag, has, tc.wantDanger)
			}
			if len(args) < 2 || args[0] != "--permission-mode" || args[1] != tc.wantMode {
				t.Errorf("argv %q, want --permission-mode %s first", args, tc.wantMode)
			}
			if has := strings.Contains(errOut.String(), noDangerEnv+"="); has != tc.wantWarn {
				t.Errorf("stderr %q: warning = %t, want %t", errOut.String(), has, tc.wantWarn)
			}
		})
	}
}

// TestSurfaceLaunch_NoDanger is CAM-2422 for `forgectl surface launch`'s
// interactive invocation: the flag and the environment variable drop the
// bypass flag allow_danger adds, an unreadable value counts as on, and a
// config without allow_danger is unchanged.
//
// Staged breaks: dropping `req.NoDanger = ...` from buildSurfaceLaunchInvocation
// turned the flag and env rows red; dropping only the env read turned the env
// rows red.
func TestSurfaceLaunch_NoDanger(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allow      bool
		flag       bool
		env        string
		wantDanger bool
		wantWarn   bool
	}{
		{"config on, no switch", true, false, "", true, false},
		{"config on, flag", true, true, "", false, false},
		{"config on, env 1", true, false, "1", false, false},
		{"config on, env invalid", true, false, "maybe", false, true},
		{"config off, flag", false, true, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(noDangerEnv, tc.env)
			allow := tc.allow
			cfg := config.LaunchConfig{Defaults: config.LaunchDefaults{
				Harness: "claude", BinaryPath: stubHarnessBinary(t), PermissionMode: "plan", AllowDanger: &allow,
			}}
			target := t.TempDir()
			var stderr bytes.Buffer
			built, err := buildSurfaceLaunchInvocation(cfg, target, nil, nil, "", true, "", false, tc.flag, "", &stderr)
			if err != nil {
				t.Fatalf("buildSurfaceLaunchInvocation: %v", err)
			}
			args := built.Invocation.Args
			if has := slices.Contains(args, testDangerFlag); has != tc.wantDanger {
				t.Errorf("argv %q: has %s = %t, want %t", args, testDangerFlag, has, tc.wantDanger)
			}
			if has := strings.Contains(stderr.String(), noDangerEnv+"="); has != tc.wantWarn {
				t.Errorf("stderr %q: warning = %t, want %t", stderr.String(), has, tc.wantWarn)
			}
			if !tc.allow {
				plain, err := buildSurfaceLaunchInvocation(cfg, target, nil, nil, "", true, "", false, false, "", &bytes.Buffer{})
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(plain.Invocation.Args, args) {
					t.Errorf("argv %q, want unchanged %q", args, plain.Invocation.Args)
				}
			}
		})
	}
}
