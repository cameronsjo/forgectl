// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdrcli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// runWithProbe runs the herdr root with args through runRoot, with the probe
// policy forced to unsafe, and returns stdout, stderr and the exit code. It
// fails the test unless runRoot asked the probe policy exactly once, for the
// theme's mode, so a runRoot that skipped fangsafe.Execute's policy would not
// pass.
func runWithProbe(t *testing.T, unsafe bool, args ...string) (string, string, int) {
	t.Helper()
	th := theme.Default()
	var asked []theme.Mode
	prev := herdrProbeUnsafe
	herdrProbeUnsafe = func(m theme.Mode) bool { asked = append(asked, m); return unsafe }
	t.Cleanup(func() { herdrProbeUnsafe = prev })

	root := newHerdrCmd(module.Deps{Runner: &exec.FakeRunner{}, Theme: th})
	root.Version = "test"
	root.SilenceUsage = true
	root.SilenceErrors = true
	root.AddCommand(
		&cobra.Command{Use: "fail", RunE: func(*cobra.Command, []string) error { return errors.New("it broke") }},
		&cobra.Command{Use: "silent", RunE: func(*cobra.Command, []string) error { return &silentCodedError{code: 3} }},
	)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	code := 0
	if err := runRoot(context.Background(), root, th); err != nil {
		code = ExitCode(err)
	}
	if len(asked) != 1 || asked[0] != th.Mode() {
		t.Errorf("%v: probe policy asked %v; want once, for %v", args, asked, th.Mode())
	}
	return out.String(), errOut.String(), code
}

// TestRunRoot_ProbeFreePathMatchesFang pins that forgectl-herdr renders through
// fangsafe.Execute (#1567) and that skipping fang's background query (#1152)
// changes no frame: --help, --version, an error frame and a silent coded
// error read and exit the same either way.
func TestRunRoot_ProbeFreePathMatchesFang(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, args := range [][]string{{"--help"}, {"--version"}, {"fail"}, {"silent"}} {
		fangOut, fangErr, fangCode := runWithProbe(t, false, args...)
		safeOut, safeErr, safeCode := runWithProbe(t, true, args...)
		if fangOut != safeOut || fangErr != safeErr || fangCode != safeCode {
			t.Errorf("%v: fang path (%q, %q, %d) != probe-free path (%q, %q, %d)",
				args, fangOut, fangErr, fangCode, safeOut, safeErr, safeCode)
		}
		if fangOut+fangErr == "" && args[0] != "silent" {
			t.Errorf("%v: no output on either path", args)
		}
	}
	if _, errOut, code := runWithProbe(t, true, "silent"); errOut != "" || code != 3 {
		t.Errorf("silent: stderr %q, exit %d; want no frame and exit 3", errOut, code)
	}
	if _, errOut, code := runWithProbe(t, true, "fail"); code != 1 || !bytes.Contains([]byte(errOut), []byte("It broke")) {
		t.Errorf("fail: stderr %q, exit %d; want the error frame and exit 1", errOut, code)
	}
}
