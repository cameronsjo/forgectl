// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdrcli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// runWithProbe runs the herdr root with args the way Execute does, with the
// probe policy forced to unsafe, and returns stdout, stderr and the exit code.
func runWithProbe(t *testing.T, unsafe bool, args ...string) (string, string, int) {
	t.Helper()
	th := theme.Default()
	root := newHerdrCmd(module.Deps{Runner: &exec.FakeRunner{}, Theme: th})
	root.Version = meta.Version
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
	if err := fangsafe.Execute(context.Background(), root, unsafe, herdrErrorHandler, fangsafe.PluginOptions(meta.Version, th)...); err != nil {
		code = ExitCode(err)
	}
	return out.String(), errOut.String(), code
}

// TestExecute_ProbeFreePathMatchesFang pins that skipping fang's background
// query (#1152) changes no frame of a plugin: --help, --version, an error frame
// and a silent coded error read and exit the same either way.
func TestExecute_ProbeFreePathMatchesFang(t *testing.T) {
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
