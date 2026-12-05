package cli

import (
	"context"
	"os"

	"github.com/charmbracelet/fang"
	cterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// fang v1.0.0 asks the terminal for its background every time it renders help
// or an error to a stdout TTY (#546). internal/fangsafe holds the policy and
// the probe-free executor; this file is forgectl's binding of them. forgectl
// already ignores the answer in these environments (fangTrustsProbe), so the
// colors are what they were.

// fangProbeUnsafe reports whether fang would query the terminal where
// forgectl's policy refuses it, for the configured theme mode. A seam, so
// tests can force either answer.
var fangProbeUnsafe = func(mode theme.Mode) bool {
	return fangProbeUnsafeFor(cterm.IsTerminal(os.Stdout.Fd()), mode, currentProbeEnv())
}

// fangProbeUnsafeFor is the pure decision behind fangProbeUnsafe.
func fangProbeUnsafeFor(stdoutTTY bool, mode theme.Mode, env theme.Env) bool {
	return fangsafe.ProbeUnsafeFor(stdoutTTY, mode, env)
}

// probeAllowed is forgectl's policy for a background query from the CLI.
func probeAllowed(mode theme.Mode, env theme.Env) bool {
	return fangsafe.ProbeAllowed(mode, env)
}

// currentProbeEnv reads the process's terminal facts for the probe policy.
func currentProbeEnv() theme.Env { return fangsafe.CurrentEnv() }

// fangExecute is fang.Execute, minus the background query where forgectl's
// policy refuses one. Every fang dispatch goes through it, with the same theme
// its options were built from.
func fangExecute(ctx context.Context, root *cobra.Command, th theme.Theme, opts ...fang.Option) error {
	if !fangProbeUnsafe(th.Mode()) {
		return fang.Execute(ctx, root, opts...)
	}
	return fangsafe.ExecuteWithoutProbe(ctx, root, termsafeErrorHandler, opts...)
}
