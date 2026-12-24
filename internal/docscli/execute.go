// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package docscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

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

// Execute is the entrypoint for the standalone forgectl-docs plugin binary.
func Execute(ctx context.Context) error {
	var legacyBoundary *config.LegacyMigrationBoundary
	env, err := config.CaptureEnvSnapshot()
	if err != nil {
		fmt.Fprintln(os.Stderr, safeText(err.Error()))
		return WithExitCode(err, 2)
	}
	legacyBoundary, err = config.PrepareLegacyMigrationBoundary(env, config.NativeMigrationFS())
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

	deps := module.Deps{
		Cfg:            cfg,
		Runner:         exec.OSRunner{},
		LegacyBoundary: legacyBoundary,
	}

	root := newDocsCmd(deps)
	root.Version = meta.Version
	root.SilenceUsage = true
	root.SilenceErrors = true

	if decErr := cfg.DecodeError(); decErr != nil && !asksForHelpOrVersion(os.Args[1:]) {
		// Honor --json error contract when config.toml fails to parse.
		args := os.Args[1:]
		if sub, _, findErr := root.Find(args); findErr == nil && sub != nil && argvWantsJSONIn(sub, args) {
			return docsFail(sub, sub.CommandPath(), "", decErr, 2, true)
		}
		fmt.Fprintln(os.Stderr, safeText(decErr.Error()))
		return WithExitCode(decErr, 2)
	}

	// The forgectl palette, and no background query where the policy refuses
	// one (#1152, #546).
	th := fangsafe.ThemeFromConfig(cfg.Theme, themeWarnWriter(root, os.Args[1:]), "forgectl-docs")
	return runRoot(ctx, root, th)
}

// themeWarnWriter is where a bad [theme] is named: stderr, or nowhere under
// --json, whose stderr holds only the one failure object (#1567). A verb that
// declares --json decides by its own flags; any other argv is scanned plainly.
func themeWarnWriter(root *cobra.Command, args []string) io.Writer {
	asks := fangsafe.ArgvAsksJSON(args)
	if sub, _, err := root.Find(args); err == nil && sub.Flags().Lookup("json") != nil {
		asks = argvWantsJSONIn(sub, args)
	}
	if asks {
		return io.Discard
	}
	return os.Stderr
}

// docsProbeUnsafe reports whether fang's terminal-background query would go
// where forgectl's policy refuses it: TERM=dumb, a multiplexer, NO_COLOR, or
// an explicit [theme] mode (#1152, #546). A seam, so tests can force either
// answer.
var docsProbeUnsafe = fangsafe.Unsafe

// runRoot hands root to fang with the plugin options, minus the background
// query where docsProbeUnsafe says so.
func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	return fangsafe.Execute(ctx, root, docsProbeUnsafe(th.Mode()), docsErrorHandler,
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

func docsErrorHandler(w io.Writer, styles fang.Styles, err error) {
	var silent *silentCodedError
	if chainAs(err, &silent) {
		return
	}
	fang.DefaultErrorHandler(w, styles, termsafe.Error(err))
}
