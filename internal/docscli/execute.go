// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package docscli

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

type (
	codedError       = clihost.CodedError
	silentCodedError = clihost.SilentCodedError
)

var (
	// WithExitCode wraps err so ExitCode(err) reports code instead of 1.
	WithExitCode        = clihost.WithExitCode
	ExitCode            = clihost.ExitCode
	newSilentCodedError = clihost.NewSilentCodedError
	safeLabel           = clihost.SafeLabel
	safeTitle           = clihost.SafeTitle
	safeText            = clihost.SafeText
	safeColumnPath      = clihost.SafeColumnPath
	jsonFlagParsed      = clihost.JSONFlagParsed
	jsonVerdict         = clihost.JSONVerdict
	jsonOSArgs          = func() []string { return os.Args[1:] }
)

func argvWantsJSON(cmd *cobra.Command) bool {
	return clihost.ArgvWantsJSON(cmd, jsonOSArgs)
}

// Execute is the entrypoint for the standalone forgectl-docs plugin binary.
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

	root := newDocsCmd(deps)
	root.Version = meta.Version
	root.SilenceUsage = true
	root.SilenceErrors = true

	args := os.Args[1:]
	if decErr := cfg.DecodeError(); decErr != nil && !clihost.AsksForHelpOrVersion(args) {
		if sub, _, findErr := root.Find(args); findErr == nil && sub != nil && clihost.ArgvWantsJSONIn(sub, args) {
			return docsFail(sub, sub.CommandPath(), "", decErr, clihost.ExitUsage, true)
		}
		fmt.Fprintln(os.Stderr, safeText(decErr.Error()))
		return WithExitCode(decErr, clihost.ExitUsage)
	}

	th := fangsafe.ThemeFromConfig(cfg.Theme, clihost.ThemeWarnWriter(root, args), "forgectl-docs")
	return runRoot(ctx, root, th)
}

// docsProbeUnsafe reports whether fang's terminal-background query would go
// where forgectl's policy refuses it: TERM=dumb, a multiplexer, NO_COLOR, or
// an explicit [theme] mode (#1152, #546). A seam, so tests can force either
// answer.
var docsProbeUnsafe = fangsafe.Unsafe

func runRoot(ctx context.Context, root *cobra.Command, th theme.Theme) error {
	return clihost.RunRoot(ctx, root, th, docsProbeUnsafe)
}
