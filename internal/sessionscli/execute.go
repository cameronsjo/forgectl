// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/clihost"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const (
	exitOK          = clihost.ExitOK
	exitFailed      = clihost.ExitFailed
	exitUsage       = clihost.ExitUsage
	titleMaxRunes   = clihost.TitleMaxRunes
	snippetMaxRunes = clihost.SnippetMaxRunes
)

var (
	WithExitCode = clihost.WithExitCode
	ExitCode     = clihost.ExitCode
	safeLabel    = clihost.SafeLabel
	safeTitle    = clihost.SafeTitle
	safeSnippet  = clihost.SafeSnippet
	safeText     = clihost.SafeText
	safePath     = clihost.SafePath
)

// Execute is the entrypoint for the standalone forgectl-sessions plugin binary.
func Execute(ctx context.Context) error {
	cfg, closer, err := clihost.LoadStartupConfig()
	if err != nil {
		return err
	}
	defer closer.Close() //nolint:errcheck

	deps := module.Deps{
		Cfg:    cfg,
		Runner: exec.OSRunner{},
	}

	root := newPreparedSessionsRoot(deps)
	args := os.Args[1:]

	if decErr := cfg.DecodeError(); decErr != nil && !clihost.AsksForHelpOrVersion(args) {
		if sub, _, findErr := root.Find(args); findErr == nil && sub != nil && clihost.ArgvWantsJSONIn(sub, args) {
			return clihost.JSONFailure(sub, WithExitCode(decErr, exitUsage), true, jsonCodeFailed)
		}
		fmt.Fprintln(os.Stderr, safeText(decErr.Error()))
		return WithExitCode(decErr, exitUsage)
	}

	th := fangsafe.ThemeFromConfig(cfg.Theme, clihost.ThemeWarnWriter(root, args), "forgectl-sessions")
	if err := clihost.CheckUnknownSubcommand(root, args); err != nil {
		if fangsafe.ArgvAsksJSON(args) {
			return clihost.JSONFailure(root, err, true, jsonCodeUnknownCommand)
		}
		shim := &cobra.Command{
			Use:           root.Use,
			SilenceUsage:  true,
			SilenceErrors: true,
			RunE:          func(*cobra.Command, []string) error { return err },
		}
		shim.SetOut(root.OutOrStdout())
		shim.SetErr(root.ErrOrStderr())
		shim.SetArgs([]string{})
		return runRoot(ctx, shim, th)
	}
	return runRoot(ctx, root, th)
}

func newPreparedSessionsRoot(deps module.Deps) *cobra.Command {
	root := newSessionsCmd(deps)
	root.Version = meta.Version
	root.SilenceUsage = true
	root.SilenceErrors = true
	clihost.ClassifyUsageErrors(root)
	clihost.InstallJSONErrorContract(root, func() []string { return jsonOSArgs() }, jsonCodeUsage, runFailureCode)
	return root
}

var sessionsProbeUnsafe = fangsafe.Unsafe

func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	return clihost.RunRoot(ctx, root, th, sessionsProbeUnsafe)
}
