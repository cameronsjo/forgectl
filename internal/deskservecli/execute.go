// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/clihost"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const (
	deskExitUsage = clihost.ExitUsage
	deskQuoteMax  = 120
)

var (
	WithExitCode = clihost.WithExitCode
	ExitCode     = clihost.ExitCode
)

func deskUsage(format string, args ...any) error {
	return WithExitCode(fmt.Errorf(format, args...), deskExitUsage)
}

// Execute is the entrypoint for the standalone forgectl-desk-serve binary.
func Execute(ctx context.Context) error {
	cfg, closer, err := clihost.LoadStartupConfig()
	if err != nil {
		return err
	}
	defer closer.Close() //nolint:errcheck

	root := newServeCmd()
	root.Version = meta.Version
	root.SilenceUsage = true
	root.SilenceErrors = true
	clihost.ClassifyUsageErrors(root)

	if decErr := cfg.DecodeError(); decErr != nil && !clihost.AsksForHelpOrVersion(os.Args[1:]) {
		fmt.Fprintln(os.Stderr, clihost.SafeText(decErr.Error()))
		return WithExitCode(decErr, deskExitUsage)
	}

	th := fangsafe.ThemeFromConfig(cfg.Theme, os.Stderr, "forgectl-desk-serve")
	return runRoot(ctx, root, th)
}

var serveProbeUnsafe = fangsafe.Unsafe

func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	return clihost.RunRoot(ctx, root, th, serveProbeUnsafe)
}
