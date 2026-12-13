package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// A handoff launch (`surface launch <dir> --brief @<file>` with no
// --worktree, CAM-2556) opens an interactive session in an existing folder
// whose first prompt is the brief. It is the plain interactive launch with a
// prompt: the same target resolution, posture, environment, settings root and
// folder-trust preflight, and none of a worker's parts. There is no worktree,
// no branch, no ledger row, no mail registration, no REPORT marker, no
// launch envelope and no provenance note: the harness's first turn is the
// file's text as written.
//
// It runs under hc only, which starts every terminal with `hc run --bg`, so
// the session never takes focus from the operator's pane. A handoff that
// cannot launch exits non-zero and names the brief's path on stderr, so the
// operator can start it by hand.

// handoffBrief is a handoff launch's brief: its file and its checked text,
// and what is known about whether its session started.
type handoffBrief struct {
	path  string
	text  string
	state handoffState
}

// handoffState is what a failed handoff can say about its session.
type handoffState uint8

const (
	// handoffNotStarted: the failure came before hc could create anything,
	// or hc refused, or the service closed what it created.
	handoffNotStarted handoffState = iota
	// handoffMayHaveStarted: hc may have created the terminal and did not
	// say, or what it created could not be closed.
	handoffMayHaveStarted
	// handoffStarted: the session is running; only the output failed.
	handoffStarted
)

// launchFailed records what a failed service.Launch says about the session.
// Only a definitive refusal, or a created terminal the service closed again,
// counts as not started.
func (h *handoffBrief) launchFailed(err error) {
	if h == nil {
		return
	}
	var le *surface.LaunchError
	if errors.As(err, &le) {
		switch {
		case le.Outcome == backend.NotMutated,
			le.Outcome == backend.RefKnown && (le.Cleanup == backend.CleanupClosed || le.Cleanup == backend.CleanupAlreadyGone):
			return
		}
	}
	h.state = handoffMayHaveStarted
}

// launched records that the session is running.
func (h *handoffBrief) launched() {
	if h != nil {
		h.state = handoffStarted
	}
}

// failureLine is the stderr line a failed handoff prints, naming its brief.
func (h *handoffBrief) failureLine() string {
	brief := safePath(h.path)
	switch h.state {
	case handoffNotStarted:
		return "forgectl: the handoff did not launch; its brief is " + brief
	case handoffStarted:
		return "forgectl: the handoff launched, but its result could not be printed; its brief is " + brief
	default:
		return "forgectl: the handoff may have launched (check hc ls before starting it again); its brief is " + brief
	}
}

// handoffPlan is the handoff half of a launch preview or result.
type handoffPlan struct {
	// Brief is the absolute path of the brief file. Its text is never
	// printed.
	Brief string `json:"brief"`
}

// prompt is the harness's first turn, or "" for a plain launch.
func (h *handoffBrief) prompt() string {
	if h == nil {
		return ""
	}
	return h.text
}

// plan is the handoff half of a preview or result, or nil for a plain launch.
func (h *handoffBrief) plan() *handoffPlan {
	if h == nil {
		return nil
	}
	return &handoffPlan{Brief: h.path}
}

var (
	// errHandoffBriefNotFile refuses inline brief text on a handoff: a failed
	// handoff names the brief's file, so there must be one.
	errHandoffBriefNotFile = errors.New("a handoff --brief must be @<file>, so a launch that fails can name the brief; pass --worktree for a worker brief given as text")
	// errHandoffNeedsHc refuses a handoff on any surface but hc, the one
	// whose launch is known not to take focus (hc run --bg).
	errHandoffNeedsHc = errors.New("a handoff launch (--brief without --worktree) needs --surface hc, which starts the session in the background without taking focus")
	// errHandoffNeedsName refuses a handoff with no --name: the session's
	// terminal is named for the handoff, not for the folder.
	errHandoffNeedsName = errors.New("a handoff launch (--brief without --worktree) needs --name <slug>")
)

// runHandoffLaunch is runSurfaceLaunch for --brief without --worktree.
// Every refusal after the brief's path is known prints that path.
func runHandoffLaunch(cmd *cobra.Command, deps module.Deps, opts surfaceLaunchOptions) error {
	rel, ok := strings.CutPrefix(opts.Brief, "@")
	if !ok || rel == "" {
		if err := checkSurfaceLaunchCommon(opts); err != nil {
			return err
		}
		return WithExitCode(errHandoffBriefNotFile, exitUsage)
	}
	path, err := filepath.Abs(rel)
	if err != nil {
		return WithExitCode(fmt.Errorf("brief file: %w", termsafe.Error(err)), exitUsage)
	}
	h := &handoffBrief{path: path}
	err = launchHandoff(cmd, deps, opts, h)
	if err != nil {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), h.failureLine())
	}
	return err
}

// launchHandoff checks the handoff's own flags, reads the brief, and runs the
// interactive launch with it.
func launchHandoff(cmd *cobra.Command, deps module.Deps, opts surfaceLaunchOptions, h *handoffBrief) error {
	if err := checkSurfaceLaunchCommon(opts); err != nil {
		return err
	}
	if err := refuseWorkerOnlyFlags(opts); err != nil {
		return err
	}
	if opts.Backend != workerSurfaceHc {
		if opts.HerdrSpace != "" {
			return WithExitCode(errHerdrSpaceNeedsHc, exitUsage)
		}
		if opts.Parent != "" {
			return WithExitCode(errParentNeedsHc, exitUsage)
		}
		if _, err := parseBackendKind(opts.Backend); err != nil {
			return WithExitCode(err, exitUsage)
		}
		if opts.Backend != "rex" {
			return WithExitCode(fmt.Errorf("--surface %s: %w", opts.Backend, errLegacyBackend), exitUsage)
		}
		return WithExitCode(errHandoffNeedsHc, exitUsage)
	}
	if opts.DisplayName == "" {
		return WithExitCode(errHandoffNeedsName, exitUsage)
	}
	// Checked before the adapter so a bad --parent is a usage error even
	// when hc is not installed, as a worker launch checks it.
	if opts.Parent != "" && !hcadapter.ValidAddress(opts.Parent) {
		return WithExitCode(fmt.Errorf("--parent: %w", hcadapter.ErrBadParent), exitUsage)
	}
	text, err := readBriefArg("@" + h.path)
	if err != nil {
		return WithExitCode(err, exitUsage)
	}
	if err := worker.CheckBrief(text, worker.ViaLaunch); err != nil {
		return WithExitCode(err, exitUsage)
	}
	h.text = text
	return runInteractiveLaunch(cmd, deps, opts, h)
}

// placeHandoff applies --herdr-space and --parent to a handoff's hc adapter,
// as a worker launch does: the label shows the terminal in that herdr-app
// space, and the parent nests it under the launcher's terminal without tying
// its life to it (hc run --outlive-parent).
func placeHandoff(adapter backend.Adapter, opts surfaceLaunchOptions) error {
	if opts.HerdrSpace == "" && opts.Parent == "" {
		return nil
	}
	hc, ok := adapter.(*hcadapter.Adapter)
	if !ok {
		return errors.New("forgectl: the hc adapter has an unexpected type")
	}
	if opts.HerdrSpace != "" {
		if err := hc.ShowInSpace(opts.HerdrSpace); err != nil {
			return WithExitCode(fmt.Errorf("--herdr-space: %w", err), exitUsage)
		}
	}
	if opts.Parent != "" {
		if err := hc.NestUnder(opts.Parent); err != nil {
			return WithExitCode(fmt.Errorf("--parent: %w", err), exitUsage)
		}
	}
	return nil
}
