// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package clihost

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/meta"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// EnvConfigPath derives the config.toml path from an already-captured
// EnvSnapshot, refusing control characters so a hostile $HOME or
// $XDG_CONFIG_HOME is never opened.
func EnvConfigPath(env config.EnvSnapshot) string {
	for _, v := range []string{env.Home, env.XDGConfigHome, env.UserConfigHome} {
		for _, r := range v {
			if unicode.IsControl(r) {
				return ""
			}
		}
	}
	base := env.UserConfigHome
	if base == "" {
		if env.Home == "" && env.XDGConfigHome == "" {
			return ""
		}
		var err error
		if base, err = os.UserConfigDir(); err != nil {
			return ""
		}
	}
	return filepath.Clean(filepath.Join(base, "forgectl", "config.toml"))
}

// LoadStartupConfig captures the process environment snapshot, loads
// config.toml when its resolved path is safe, and initializes the logger. On
// an invalid environment ($HOME unset or relative $XDG_CONFIG_HOME), it writes
// one sanitized diagnostic line to os.Stderr and returns an ExitUsage error.
func LoadStartupConfig() (config.Config, io.Closer, error) {
	env, err := config.CaptureEnvSnapshot()
	if err != nil {
		fmt.Fprintln(os.Stderr, SafeText(err.Error()))
		return config.Config{}, nil, WithExitCode(err, ExitUsage)
	}
	var cfg config.Config
	if configPath := EnvConfigPath(env); configPath != "" {
		cfg = config.LoadPath(configPath)
	}
	closer := config.SetupLogger(cfg)
	return cfg, closer, nil
}

// ThemeWarnWriter returns os.Stderr when args do not request --json on root,
// or io.Discard under --json so stderr carries only the structured JSON error.
func ThemeWarnWriter(root *cobra.Command, args []string) io.Writer {
	asks := fangsafe.ArgvAsksJSON(args)
	if sub, _, err := root.Find(args); err == nil && sub != nil && sub.Flags().Lookup("json") != nil {
		asks = ArgvWantsJSONIn(sub, args)
	}
	if asks {
		return io.Discard
	}
	return os.Stderr
}

// AsksForHelpOrVersion reports whether args request help or version before the
// "--" sentinel.
func AsksForHelpOrVersion(args []string) bool {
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

// CheckUnknownSubcommand returns an ExitUsage error when args name an unknown
// immediate subcommand of root.
func CheckUnknownSubcommand(root *cobra.Command, args []string) error {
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
		return WithExitCode(fmt.Errorf("unknown command %q for %q", termsafe.QuoteArgMax(a, termsafe.ArgEchoMaxRunes), root.Name()), ExitUsage)
	}
	return nil
}

// ErrorHandler renders err through fang's default error handler after
// terminal-safety sanitization, suppressing output for SilentCodedError.
func ErrorHandler(w io.Writer, styles fang.Styles, err error) {
	var silent *SilentCodedError
	if ChainAs(err, &silent) {
		return
	}
	fang.DefaultErrorHandler(w, styles, termsafe.Error(err))
}

// RunRoot executes root under fangsafe with plugin options andprobe-policy
// enforcement, mapping untagged unknown-flag failures to ExitUsage.
func RunRoot(ctx context.Context, root *cobra.Command, th theme.Theme, probeUnsafe func(theme.Mode) bool) error {
	if probeUnsafe == nil {
		probeUnsafe = fangsafe.Unsafe
	}
	err := fangsafe.Execute(ctx, root, probeUnsafe(th.Mode()), ErrorHandler,
		fangsafe.PluginOptions(meta.Version, th)...)
	if err != nil && ExitCode(err) == ExitFailed && strings.HasPrefix(err.Error(), "unknown flag:") {
		return WithExitCode(err, ExitUsage)
	}
	return err
}
