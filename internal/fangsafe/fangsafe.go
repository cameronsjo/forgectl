// Package fangsafe runs fang without its terminal-background query where
// forgectl's policy refuses one. Every binary that renders through fang uses
// it: forgectl (internal/cli) and the forgectl-herdr and forgectl-docs
// plugins (internal/herdrcli, internal/docscli).
//
// fang v1.0.0 asks the terminal for its background (an OSC 11 and a DA1
// query) every time it renders help or an error to a stdout TTY, and has no
// option to skip it (#546; fang v2 is the same). Where forgectl's own policy
// refuses a probe — a multiplexer that swallows the reply, NO_COLOR,
// TERM=dumb, or an explicit [theme] mode — the query bytes land in the
// output, and a terminal that never answers stalls each render for about
// 4.5 s.
//
// The probe sits in lipgloss.HasDarkBackground, which on Unix asks only when
// both stdin and stdout are terminals. So the probe-free path runs fang's own
// help renderer and error styles with os.Stdin pointed at /dev/null for the
// length of the render, and nothing else changes: the same styled frames, the
// same handler, no query. Execute picks that path when the policy refuses a
// probe.
//
// A binary with no color-scheme override would get fang's dark fallback on
// that path, so the plugins pass PluginOptions, which carries the forgectl
// palette resolved from [theme] by ThemeFromConfig.
package fangsafe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/fang"
	cterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tui"
)

// ProbeAllowed is forgectl's policy for a background query from the CLI:
// theme.ShouldProbe, and not TERM=dumb, which cannot answer either (#1152).
func ProbeAllowed(mode theme.Mode, env theme.Env) bool {
	return theme.ShouldProbe(mode, env) && !tui.DumbTerminal(env.Term)
}

// ProbeUnsafeFor reports whether fang would query the terminal where
// ProbeAllowed refuses it. fang asks only on a stdout TTY, and with stdin not
// a terminal lipgloss never asks, so there is nothing to suppress then.
func ProbeUnsafeFor(stdoutTTY bool, mode theme.Mode, env theme.Env) bool {
	return stdoutTTY && env.StdinTTY && !ProbeAllowed(mode, env)
}

// CurrentEnv reads the process's terminal facts for the probe policy.
func CurrentEnv() theme.Env {
	return theme.Env{
		StdinTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		StdoutTTY: term.IsTerminal(int(os.Stdout.Fd())),
		Term:      os.Getenv("TERM"),
		NoColor:   os.Getenv("NO_COLOR") != "",
	}
}

// Unsafe reports, for the running process, whether fang would query a
// terminal that ProbeAllowed refuses, for the configured theme mode.
func Unsafe(mode theme.Mode) bool {
	return ProbeUnsafeFor(cterm.IsTerminal(os.Stdout.Fd()), mode, CurrentEnv())
}

// TrustsProbe reports whether to believe the background fang detected: fang
// asks only when stdout is a terminal (and otherwise hands over a hard-coded
// light placeholder), and the policy must allow a probe here.
func TrustsProbe() bool {
	return TrustsProbeFor(cterm.IsTerminal(os.Stdout.Fd()), CurrentEnv())
}

// TrustsProbeFor is the pure decision behind TrustsProbe.
func TrustsProbeFor(fangProbed bool, env theme.Env) bool {
	return fangProbed && ProbeAllowed(theme.ModeAuto, env)
}

// PluginOptions is the fang setup the plugin binaries share: version and the
// forgectl palette (th, with fang's detected background believed only where
// TrustsProbe says so, so the no-probe path keeps the configured or default
// colors rather than fang's dark fallback). Execute adds the error handler.
func PluginOptions(version string, th theme.Theme) []fang.Option {
	return []fang.Option{
		fang.WithVersion(version),
		fang.WithColorSchemeFunc(th.Fang(TrustsProbe())),
	}
}

// warnMaxRunes caps the [theme] warning line, the same cap the binaries use
// for their own text output (cli textMaxRunes).
const warnMaxRunes = 1280

// ThemeFromConfig resolves [theme] for forgectl (cli resolveTheme) and its
// plugins: an explicit mode picks light or dark, auto resolves dark without
// a probe.
// A bad [theme] is named once on warn, prefixed with the binary's name, and
// the default theme is used. A caller asked for --json passes io.Discard: its
// stderr holds only the JSON failure object, and colors change nothing it
// prints (#1567). doctor and launch doctor still report the bad section.
func ThemeFromConfig(c config.ThemeConfig, warn io.Writer, binary string) theme.Theme {
	opts, err := theme.FromConfig(c)
	if err != nil {
		_, _ = fmt.Fprintln(warn, binary+": "+termsafe.SafeLineMax("[theme] ignored: "+err.Error(), warnMaxRunes))
		return theme.Default()
	}
	return theme.New(opts, theme.Detect(opts.Mode, theme.Env{}, nil))
}

// ArgvAsksJSON reports whether args ask for --json before any `--`: a bare
// --json, or --json=<bool>, the last one winning. It knows no flag table, so
// a --json that is another flag's value counts too; a caller with the target
// command at hand asks that command first.
func ArgvAsksJSON(args []string) bool {
	want := false
	for _, a := range args {
		switch {
		case a == "--":
			return want
		case a == "--json":
			want = true
		case strings.HasPrefix(a, "--json="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json=")); err == nil {
				want = v
			}
		}
	}
	return want
}

// Execute is fang.Execute when unsafe is false, and the probe-free run when
// it is true. handler draws a root error on the probe-free path and is added
// to opts for fang's own path, so callers name it once.
func Execute(ctx context.Context, root *cobra.Command, unsafe bool, handler fang.ErrorHandler, opts ...fang.Option) error {
	opts = append(slices.Clone(opts), fang.WithErrorHandler(handler))
	if !unsafe {
		return fang.Execute(ctx, root, opts...)
	}
	return executeWithoutProbe(ctx, root, handler, opts...)
}

// errSetup is what the throwaway command returns so fang hands its error
// styles to the capturing handler.
var errSetup = errors.New("fang setup")

// executeWithoutProbe does what fang.Execute does (help function, version,
// silenced cobra output, the man command, styled error frame) with fang's
// own pieces, taken from a throwaway run with no terminal on stdin. It then
// runs root itself, so no fang render ever sees a terminal on stdin. A
// root error is drawn with handler, the same handler opts would give fang.
func executeWithoutProbe(ctx context.Context, root *cobra.Command, handler fang.ErrorHandler, opts ...fang.Option) error {
	var styles fang.Styles
	setup := &cobra.Command{
		Use:  root.Use,
		RunE: func(*cobra.Command, []string) error { return errSetup },
	}
	setup.SetArgs([]string{}) // empty, not nil: nil makes cobra read os.Args
	setup.SetOut(io.Discard)
	setup.SetErr(io.Discard)
	capture := fang.WithErrorHandler(func(_ io.Writer, s fang.Styles, _ error) { styles = s })
	WithoutTerminalStdin(func() {
		_ = fang.Execute(ctx, setup, append(slices.Clone(opts), capture)...)
	})

	// fang's help function renders whatever command cobra hands it; only its
	// colour lookup reads stdin, so it runs with stdin swapped too.
	help := setup.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		WithoutTerminalStdin(func() { help(c, args) })
	})
	root.Version = setup.Version
	root.SilenceUsage = true
	root.SilenceErrors = true
	if man, _, err := setup.Find([]string{"man"}); err == nil && man != setup {
		setup.RemoveCommand(man)
		root.AddCommand(man)
	}

	if err := root.ExecuteContext(ctx); err != nil {
		handler(colorprofile.NewWriter(root.ErrOrStderr(), os.Environ()), styles, err)
		return err //nolint:wrapcheck // returned as is, the way fang.Execute does
	}
	return nil
}

// WithoutTerminalStdin runs fn with os.Stdin pointed at the null device, then
// puts it back. If the null device cannot be opened, fn runs as it is: a
// stray query is better than a lost help page.
func WithoutTerminalStdin(fn func()) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		fn()
		return
	}
	prev := os.Stdin
	os.Stdin = null
	defer func() {
		os.Stdin = prev
		_ = null.Close()
	}()
	fn()
}
