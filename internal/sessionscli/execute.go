// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// Execute is the entrypoint for the standalone forgectl-sessions plugin binary.
func Execute(ctx context.Context) error {
	env, err := config.CaptureEnvSnapshot()
	if err != nil {
		fmt.Fprintln(os.Stderr, safeText(err.Error()))
		return WithExitCode(err, exitUsage)
	}
	legacyBoundary, err := config.PrepareLegacyMigrationBoundary(env, config.NativeMigrationFS())
	if err != nil {
		fmt.Fprintln(os.Stderr, safeText(err.Error()))
		return WithExitCode(err, exitFailed)
	}
	defer legacyBoundary.Close() //nolint:errcheck

	var cfg config.Config
	if !errors.Is(legacyBoundary.Refusal, config.ErrLegacyPathControl) {
		cfg = config.LoadPath(legacyBoundary.ConfigPath)
	}
	closer := config.SetupLogger(cfg)
	defer closer.Close() //nolint:errcheck

	deps := module.Deps{
		Cfg:            cfg,
		Runner:         exec.OSRunner{},
		LegacyBoundary: legacyBoundary,
	}

	root := newPreparedSessionsRoot(deps)
	args := os.Args[1:]

	if decErr := cfg.DecodeError(); decErr != nil && !asksForHelpOrVersion(args) {
		if sub, _, findErr := root.Find(args); findErr == nil && sub != nil && argvWantsJSONIn(sub, args) {
			return jsonFailure(sub, WithExitCode(decErr, exitUsage), true, jsonCodeFailed)
		}
		fmt.Fprintln(os.Stderr, safeText(decErr.Error()))
		return WithExitCode(decErr, exitUsage)
	}

	th := fangsafe.ThemeFromConfig(cfg.Theme, themeWarnWriter(root, args), "forgectl-sessions")
	if err := checkUnknownSubcommand(root, args); err != nil {
		if fangsafe.ArgvAsksJSON(args) {
			return jsonFailure(root, err, true, jsonCodeUnknownCommand)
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
	classifyUsageErrors(root)
	installJSONErrorContract(root)
	return root
}

func checkUnknownSubcommand(root *cobra.Command, args []string) error {
	for _, a := range args {
		if a == "--" {
			return nil
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "help", "completion":
			return nil
		}
		for _, sub := range root.Commands() {
			if sub.Name() == a {
				return nil
			}
			for _, al := range sub.Aliases {
				if al == a {
					return nil
				}
			}
		}
		return WithExitCode(fmt.Errorf("unknown command %q for %q", termsafe.QuoteArgMax(a, termsafe.ArgEchoMaxRunes), root.Name()), exitUsage)
	}
	return nil
}

func themeWarnWriter(root *cobra.Command, args []string) io.Writer {
	asks := fangsafe.ArgvAsksJSON(args)
	if sub, _, err := root.Find(args); err == nil && sub != nil && sub.Flags().Lookup("json") != nil {
		asks = argvWantsJSONIn(sub, args)
	}
	if asks {
		return io.Discard
	}
	return os.Stderr
}

var sessionsProbeUnsafe = fangsafe.Unsafe

func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	err := fangsafe.Execute(ctx, root, sessionsProbeUnsafe(th.Mode()), sessionsErrorHandler,
		fangsafe.PluginOptions(meta.Version, th)...)
	if err != nil && ExitCode(err) == exitFailed && strings.HasPrefix(err.Error(), "unknown flag:") {
		return WithExitCode(err, exitUsage)
	}
	return err
}

func asksForHelpOrVersion(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		switch a {
		case "-h", "--help", "--version", "help":
			return true
		}
	}
	return false
}

func sessionsErrorHandler(w io.Writer, styles fang.Styles, err error) {
	var silent *silentCodedError
	if chainAs(err, &silent) {
		return
	}
	fang.DefaultErrorHandler(w, styles, termsafe.Error(err))
}
