// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/launch"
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
	argv := append(tabEnv(), forgectl, "resume")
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

// tabEnv is the env(1) prefix that gives a tab this run's CLAUDE_CONFIG_DIR,
// XDG_CONFIG_HOME and FORGECTL_CLAUDE_BIN, or nothing when none is set.
// herdr-app starts a tab with its own environment, so without it the tab could
// miss the session, take its launch posture from another config than the one
// checked here, or run another claude.
func tabEnv() []string {
	var set []string
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		dir := os.Getenv(name)
		if dir == "" {
			continue
		}
		// A relative one names a folder under this directory, not the tab's.
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		set = append(set, name+"="+dir)
	}
	if bin := os.Getenv(envClaudeBin); bin != "" {
		// Resolved as a resume resolves it, so ~ or a relative path names the
		// same file from the tab's folder. One that does not resolve has already
		// refused the session; a dry run still prints it.
		if path, err := launch.ClaudePath(config.LaunchDefaults{}); err == nil {
			bin = path
		}
		set = append(set, envClaudeBin+"="+bin)
	}
	if len(set) == 0 {
		return nil
	}
	return append([]string{"/usr/bin/env"}, set...)
}

// tabAllowsDanger reports whether allow_danger reaches claude in s's tab. The
// tab is a terminal, so it applies there even when this run's stdout is piped.
func tabAllowsDanger(deps module.Deps, s resume.Session, flags resumeFlags) bool {
	if flags.noDanger {
		return false
	}
	lc, _ := resolveLaunchConfig(deps.LegacyBoundary, deps.Cfg, "")
	profile, err := launch.Resolve(lc, s.Cwd)
	return err == nil && profile.AllowDanger
}

// checkTabSession makes every check a real resume of s makes before it writes
// or execs, by running its dry run with the output dropped.
func checkTabSession(deps module.Deps, s resume.Session, flags resumeFlags) error {
	if !resume.ValidSessionID(s.ID) {
		return WithExitCode(fmt.Errorf("%s is not a session id", safeLabel(s.ID)), exitFailed)
	}
	if s.Cwd != "" {
		if err := herdr.CheckTabFolder(s.Cwd); err != nil {
			return WithExitCode(err, exitFailed)
		}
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
	_, err := openInHerdr(cmd, deps, sessions, flags)
	return err
}

// openInHerdr is resumeInHerdr, also returning the sessions whose tab opened.
func openInHerdr(cmd *cobra.Command, deps module.Deps, sessions []resume.Session, flags resumeFlags) ([]resume.Session, error) {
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
		return nil, WithExitCode(termsafe.Error(err), exitFailed)
	}

	refused, code := 0, exitFailed
	for _, s := range sessions {
		refusal := checkTabSession(deps, s, flags)
		if flags.dryRun {
			_, _ = fmt.Fprintf(out, "session %s\n", safeLabel(s.ID))
			_, _ = fmt.Fprintf(out, "name    %s\n", safeName(s))
			_, _ = fmt.Fprintf(out, "cwd     %s\n", safeColumnPath(s.Cwd))
			_, _ = fmt.Fprintf(out, "tab     %s\n", termsafe.QuoteArgv(tabArgv(forgectl, s.ID, flags)))
			if refusal == nil && tabAllowsDanger(deps, s, flags) {
				_, _ = fmt.Fprintln(out, "danger  allow_danger applies: claude gets --allow-dangerously-skip-permissions; --no-danger withholds it")
			}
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
		return nil, WithExitCode(fmt.Errorf("%d of %d session(s) cannot be resumed, so no tab was opened — each is named above", refused, len(sessions)), code)
	}

	app := herdr.NewApp(deps.Runner)
	if err := herdr.CheckOpenTab(ctx, deps.Runner); err != nil {
		return nil, WithExitCode(fmt.Errorf("opening sessions in tabs needs herdr-app: %w; without it, resume one session at a time", termsafe.Error(err)), exitFailed)
	}
	// Read once, so a person who changes space while the tabs open does not
	// scatter them.
	space, err := app.LocalSpace(ctx)
	if errors.Is(err, herdr.ErrRemoteSpace) {
		return nil, WithExitCode(fmt.Errorf("%w; select a space on this computer first", termsafe.Error(err)), exitFailed)
	}
	if err != nil {
		return nil, WithExitCode(fmt.Errorf("read the herdr-app window (is it open?): %w", termsafe.Error(err)), exitFailed)
	}
	if flags.dryRun {
		return nil, nil
	}

	var opened []resume.Session
	for _, s := range sessions {
		argv := tabArgv(forgectl, s.ID, flags)
		err := app.OpenTab(ctx, herdr.NewTab{
			Name: safeTitle(s.Name), Space: space, Folder: s.Cwd, Argv: argv,
			// The first tab that opens, so a failed first one does not leave
			// the person looking at the old tab.
			Focus: len(opened) == 0,
		})
		if err != nil {
			_, _ = fmt.Fprintf(errOut, "forgectl: could not open a tab for %s: %s\n", safeName(s), safeText(termsafe.Error(err).Error()))
			_, _ = fmt.Fprintf(errOut, "forgectl: check herdr-app for it, then run: %s\n", termsafe.QuoteArgv(argv))
			continue
		}
		opened = append(opened, s)
		_, _ = fmt.Fprintf(out, "opened  %s  %s\n", safeLabel(s.ID), safeName(s))
	}
	if len(opened) < len(sessions) {
		return opened, WithExitCode(fmt.Errorf("opened %d of %d session(s)", len(opened), len(sessions)), exitFailed)
	}
	return opened, nil
}
