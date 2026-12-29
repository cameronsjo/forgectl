// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// Execute is the entrypoint for the standalone forgectl-desk-serve binary.
func Execute(ctx context.Context) error {
	env, err := config.CaptureEnvSnapshot()
	if err != nil {
		fmt.Fprintln(os.Stderr, safeText(err.Error()))
		return WithExitCode(err, deskExitUsage)
	}
	legacyBoundary, err := config.PrepareLegacyMigrationBoundary(env, config.NativeMigrationFS())
	if err != nil {
		fmt.Fprintln(os.Stderr, safeText(err.Error()))
		return WithExitCode(err, 1)
	}
	defer legacyBoundary.Close() //nolint:errcheck

	var cfg config.Config
	if !errors.Is(legacyBoundary.Refusal, config.ErrLegacyPathControl) {
		cfg = config.LoadPath(legacyBoundary.ConfigPath)
	}
	closer := config.SetupLogger(cfg)
	defer closer.Close() //nolint:errcheck

	root := newServeCmd()
	root.Version = meta.Version
	root.SilenceUsage = true
	root.SilenceErrors = true
	classifyUsageErrors(root)

	if decErr := cfg.DecodeError(); decErr != nil && !asksForHelpOrVersion(os.Args[1:]) {
		fmt.Fprintln(os.Stderr, safeText(decErr.Error()))
		return WithExitCode(decErr, deskExitUsage)
	}

	th := fangsafe.ThemeFromConfig(cfg.Theme, os.Stderr, "forgectl-desk-serve")
	return runRoot(ctx, root, th)
}

var serveProbeUnsafe = fangsafe.Unsafe

func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	return fangsafe.Execute(ctx, root, serveProbeUnsafe(th.Mode()), serveErrorHandler,
		fangsafe.PluginOptions(meta.Version, th)...)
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

func serveErrorHandler(w io.Writer, styles fang.Styles, err error) {
	var silent *silentCodedError
	if chainAs(err, &silent) {
		return
	}
	fang.DefaultErrorHandler(w, styles, termsafe.Error(err))
}
