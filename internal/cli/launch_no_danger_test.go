package cli

import (
	"slices"
	"strings"
	"testing"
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
