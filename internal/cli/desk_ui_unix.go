//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/tui"
)

var errDeskUIDumbTerminal = tui.DumbTerminalError("desk ui", "desk ui --frame for one frame, or desk asks")

// errDeskUINeedsTerminal is desk ui's refusal without a terminal. It names
// desk ui's own fallbacks; the dashboard's message points at desk status,
// which lists scripts, not asks (#1095).
var errDeskUINeedsTerminal = errors.New("desk ui: needs a terminal on stdin and stdout; use desk ui --frame for one frame, or desk asks")

// newDeskUICmd is an alias of the dashboard, kept for the operators and
// scripts that know it by this name (#1481).
func newDeskUICmd(dir *string, deps module.Deps) *cobra.Command {
	var frame bool
	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Open the dashboard (the same as forgectl desk)",
		Long: `ui is another name for forgectl desk, the dashboard. It lists the open asks
agents left you, after the scripts that wait, and answers the selected one: d
done, r reply, l link, s snooze. See forgectl desk --help for every key.

Snoozed, answered and withdrawn asks are not on the dashboard; forgectl desk
asks --all lists them.`,
		Example: `  forgectl desk ui
  COLUMNS=100 LINES=30 forgectl desk ui --frame`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !frame && !deskHasTerminal() {
				return WithExitCode(errDeskUINeedsTerminal, deskExitUsage)
			}
			if !frame && termIsDumb() {
				return WithExitCode(errDeskUIDumbTerminal, deskExitUsage)
			}
			return runDeskDashboard(cmd, deps, *dir, frame)
		},
	}
	cmd.Flags().BoolVar(&frame, "frame", false, "print one frame to stdout and exit; size from $COLUMNS and $LINES (default 80x40)")
	return cmd
}
