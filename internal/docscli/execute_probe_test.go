// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package docscli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/clihost"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe/fangsafetest"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// runWithProbe runs the docs root with args through runRoot, with the probe
// policy forced to unsafe, and returns stdout, stderr and the exit code. It
// fails the test unless runRoot asked the probe policy exactly once, for the
// theme's mode, so a runRoot that skipped fangsafe.Execute's policy would not
// pass.
func runWithProbe(t *testing.T, unsafe bool, args ...string) (string, string, int) {
	t.Helper()
	th := theme.Default()
	var asked []theme.Mode
	prev := docsProbeUnsafe
	docsProbeUnsafe = func(m theme.Mode) bool { asked = append(asked, m); return unsafe }
	t.Cleanup(func() { docsProbeUnsafe = prev })

	root := newDocsCmd(module.Deps{Runner: &exec.FakeRunner{}, Theme: th})
	root.Version = "test"
	root.SilenceUsage = true
	root.SilenceErrors = true
	root.AddCommand(
		&cobra.Command{Use: "fail", RunE: func(*cobra.Command, []string) error { return errors.New("it broke") }},
		&cobra.Command{Use: "silent", RunE: func(*cobra.Command, []string) error { return clihost.NewSilentCodedError(3) }},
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

// TestRunRoot_ProbeFreePathMatchesFang pins that forgectl-docs renders through
// fangsafe.Execute and that skipping fang's background query (#1152) changes
// no frame (#1567).
func TestRunRoot_ProbeFreePathMatchesFang(t *testing.T) {
	fangsafetest.AssertProbeFreePathMatchesFang(t, runWithProbe)
}
