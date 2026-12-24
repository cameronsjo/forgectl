// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// tabForgectl finds the forgectl each tab runs. Tests replace it: a test
// binary is itself a temporary build, which RelaunchBinary will not name.
var tabForgectl = resume.RelaunchBinary

// tabArgv is what one session's tab runs. forgectl resumes the session there
// rather than claude directly, so the tab gets the folder's launch posture, its
// tasks and Code Mode from the same code as a resume typed by hand.
func tabArgv(forgectl, id string, flags resumeFlags) []string {
	argv := []string{forgectl, "resume"}
	if flags.keepMode {
		argv = append(argv, resume.KeepPermissionModeFlag)
	}
	if flags.fork {
		argv = append(argv, "--fork")
	}
	if flags.noDanger {
		argv = append(argv, "--no-danger")
	}
	return append(argv, id)
}

// tabWords is a tab argv after its program, for a line of output. They are
// fixed flags and a checked session id, so they need no quoting.
func tabWords(argv []string) string { return safeText(strings.Join(argv[1:], " ")) }

// checkTabSession makes every check a real resume of s makes before it writes
// or execs, by running its dry run with the output dropped.
func checkTabSession(deps module.Deps, s resume.Session, flags resumeFlags) error {
	if !resume.ValidSessionID(s.ID) {
		return WithExitCode(fmt.Errorf("%s is not a session id", safeLabel(s.ID)), exitFailed)
	}
	quiet := &cobra.Command{}
	quiet.SetOut(io.Discard)
	quiet.SetErr(io.Discard)
	flags.dryRun = true
	return resumeSessionWith(quiet, deps.Cfg, deps.LegacyBoundary, s, flags)
}

// resumeInHerdr opens each session in its own herdr-app tab. Nothing opens
// until every session has passed its checks, so a refusal never leaves half a
// batch behind.
func resumeInHerdr(cmd *cobra.Command, deps module.Deps, sessions []resume.Session, flags resumeFlags) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// herdr-app starts a tab with its own environment, not this one's, so the
	// variable has to travel as the flag.
	envNoDanger, warn := noDangerFromEnv(os.LookupEnv)
	if warn != "" {
		_, _ = fmt.Fprintln(errOut, "forgectl: "+warn)
	}
	flags.noDanger = flags.noDanger || envNoDanger

	forgectl, err := tabForgectl()
	if err != nil {
		return WithExitCode(termsafe.Error(err), exitFailed)
	}

	refused, code := 0, exitFailed
	for _, s := range sessions {
		refusal := checkTabSession(deps, s, flags)
		if flags.dryRun {
			_, _ = fmt.Fprintf(out, "session %s\n", safeLabel(s.ID))
			_, _ = fmt.Fprintf(out, "name    %s\n", safeName(s))
			_, _ = fmt.Fprintf(out, "cwd     %s\n", safeColumnPath(s.Cwd))
			_, _ = fmt.Fprintf(out, "tab     %s %s\n", safeColumnPath(forgectl), tabWords(tabArgv(forgectl, s.ID, flags)))
		}
		if refusal == nil {
			continue
		}
		refused++
		if ExitCode(refusal) == exitUsage {
			code = exitUsage
		}
		_, _ = fmt.Fprintf(errOut, "forgectl: refused %s: %s\n", safeName(s), safeText(refusal.Error()))
	}
	if refused > 0 {
		return WithExitCode(fmt.Errorf("%d of %d session(s) cannot be resumed, so no tab was opened — each is named above", refused, len(sessions)), code)
	}

	app := herdr.NewApp(deps.Runner)
	if err := herdr.CheckOpenTab(ctx, deps.Runner); err != nil {
		return WithExitCode(fmt.Errorf("opening sessions in tabs needs herdr-app: %w; without it, resume one session at a time", termsafe.Error(err)), exitFailed)
	}
	// Read once, so a person who changes space while the tabs open does not
	// scatter them.
	space, err := app.LocalSpace(ctx)
	if errors.Is(err, herdr.ErrRemoteSpace) {
		return WithExitCode(fmt.Errorf("%w; select a space on this computer first", termsafe.Error(err)), exitFailed)
	}
	if err != nil {
		return WithExitCode(fmt.Errorf("read the herdr-app window (is it open?): %w", termsafe.Error(err)), exitFailed)
	}
	if flags.dryRun {
		return nil
	}

	opened := 0
	for _, s := range sessions {
		argv := tabArgv(forgectl, s.ID, flags)
		err := app.OpenTab(ctx, herdr.NewTab{
			Name: safeTitle(s.Name), Space: space, Folder: s.Cwd, Argv: argv,
			// The first tab that opens, so a failed first one does not leave
			// the person looking at the old tab.
			Focus: opened == 0,
		})
		if err != nil {
			_, _ = fmt.Fprintf(errOut, "forgectl: could not open a tab for %s: %s\n", safeName(s), safeText(termsafe.Error(err).Error()))
			_, _ = fmt.Fprintf(errOut, "forgectl: check herdr-app for it, then run: forgectl %s\n", tabWords(argv))
			continue
		}
		opened++
		_, _ = fmt.Fprintf(out, "opened  %s  %s\n", safeLabel(s.ID), safeName(s))
	}
	if opened < len(sessions) {
		return WithExitCode(fmt.Errorf("opened %d of %d session(s)", opened, len(sessions)), exitFailed)
	}
	return nil
}
