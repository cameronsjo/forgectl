package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/fangsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// resolveTheme builds the Theme every module receives.
//
// It never fails the run. A bad [theme] is already reported by doctor and
// launch doctor through config.ValidatePath; refusing to start over a colour
// would trade a cosmetic problem for an unusable binary, so a rejected section
// warns once on warn and falls back to the default. The theme is needed before
// the command tree exists, and only the tree can tell whether argv asks for
// --json, so Execute buffers the warning and printThemeWarning settles it.
//
// Mode resolution takes NO probe here. This runs on the plain-print path,
// where the destination is usually a pipe and an OSC 11 query would either go
// unanswered or land as stray bytes in the output. Surfaces that can safely
// ask — the Bubble Tea program, a huh form — probe themselves and rebuild via
// Theme.WithDark.
func resolveTheme(cfg config.Config, warn io.Writer) theme.Theme {
	return fangsafe.ThemeFromConfig(cfg.Theme, warn, "forgectl")
}

// printThemeWarning writes the warning resolveTheme left to w, unless args ask
// for --json: that stderr is for the one JSON failure object (#1567). doctor
// and launch doctor report the same problem on their own.
func printThemeWarning(w io.Writer, warning string, root *cobra.Command, args []string) {
	if warning == "" || asksForJSON(root, args) {
		return
	}
	_, _ = io.WriteString(w, warning)
}

// asksForJSON reports whether args ask for --json. The verb's own flags decide
// when it declares --json (a --json that is another flag's value is data).
// Any other argv is scanned plainly: an unknown verb reports under --json as
// JSON too, and a plugin or harness verb hands the flag on. On a verb without
// --json, one that is another flag's value then costs only this warning.
func asksForJSON(root *cobra.Command, args []string) bool {
	if cmd, _, err := root.Find(args); err == nil && cmd.Flags().Lookup("json") != nil {
		return argvWantsJSONIn(cmd, args)
	}
	return fangsafe.ArgvAsksJSON(args)
}
