// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tmuxcli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe/fangsafetest"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tmux"
)

// runWithProbe runs the tmux root with args through runRoot, with the probe
// policy forced to unsafe, and returns stdout, stderr and the exit code.
func runWithProbe(t *testing.T, unsafe bool, args ...string) (string, string, int) {
	t.Helper()
	prev := tmuxProbeUnsafe
	tmuxProbeUnsafe = func(theme.Mode) bool { return unsafe }
	t.Cleanup(func() { tmuxProbeUnsafe = prev })

	deps := module.Deps{Runner: &exec.FakeRunner{}, Theme: theme.Default()}
	root := newTmuxCmd(deps, tmux.New(deps.Runner))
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
	if err := runRoot(context.Background(), root, deps.Theme); err != nil {
		code = ExitCode(err)
	}
	return out.String(), errOut.String(), code
}

// TestRunRoot_ProbeFreePathMatchesFang pins that forgectl-tmux renders through
// fangsafe.Execute and that skipping fang's background query (#1152) changes
// no frame (#1567).
func TestRunRoot_ProbeFreePathMatchesFang(t *testing.T) {
	fangsafetest.AssertProbeFreePathMatchesFang(t, runWithProbe)
}
