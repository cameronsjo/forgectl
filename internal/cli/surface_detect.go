package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/herdr"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `surface detect` says which surfaces can host a worker now and whether the
// caller is inside one (forgectl#1437). It only reports: `surface launch` still
// takes no default and detects nothing.

// detectTimeout bounds the whole of detect.
const detectTimeout = 10 * time.Second

// oldestMeasuredHc is the oldest hc the worker verbs were checked against
// (the hcadapter package comment).
const oldestMeasuredHc = "0.1.15"

// Worker support, as detect reports it.
const (
	workerSupported      = "supported"
	workerSupportUnknown = "unknown"
)

// detectResult is what `surface detect --json` prints. Additive changes only
// (ADR-0008 rule 2).
type detectResult struct {
	Surfaces []detectedSurface `json:"surfaces"`
	// LaunchSurface is the --surface value `surface launch` would accept here,
	// or "" when none.
	LaunchSurface string `json:"launch_surface"`
}

// detectedSurface is one terminal manager.
type detectedSurface struct {
	Surface  string `json:"surface"`
	CLIFound bool   `json:"cli_found"`
	// Server is running, not-running or unknown.
	Server hcadapter.CoreState `json:"server"`
	// Version is the running core's; absent when none runs, because asking hc
	// for it would start one.
	Version string `json:"version,omitempty"`
	// Worker is whether this version hosts workers: supported or unknown.
	Worker string `json:"worker"`
	// CallerInside is true only when the runtime confirms the caller's terminal
	// and its program is an ancestor of this process. An inherited variable is
	// never enough.
	CallerInside bool `json:"caller_inside"`
	// Terminal is the caller's own terminal, present only when CallerInside.
	Terminal string `json:"terminal,omitempty"`
	// CallerReason says why CallerInside is false.
	CallerReason string `json:"caller_reason,omitempty"`
	// Space is the herdr-app space that shows the caller's terminal, if any.
	Space string `json:"herdr_space,omitempty"`
	// LaunchAccepts is whether `surface launch --surface <surface>` gets past
	// its own checks here; LaunchReason says why not.
	LaunchAccepts bool   `json:"launch_accepts"`
	LaunchReason  string `json:"launch_reason,omitempty"`
}

func newSurfaceDetectCmd(deps module.Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "detect",
		Short: "Show which surfaces can host a worker here, and which one you are in",
		Long: `detect reports, for each surface forgectl launches on (hc today): whether its
CLI is on PATH, whether its server is running, whether the caller is inside one
of its terminals, whether that version hosts workers, and whether surface launch
would accept it here.

It is read-only and never starts, stops or updates a server. Any hc command
starts a core when none runs, so detect connects to the core's socket first and
runs hc only when one listens. server is:

  running      a core listens for the hc session this environment selects
  not-running  nothing listens at any path hc is known to use
  unknown      a path could not be checked, or HC_SESSION is not usable

A pane variable such as HC_TERMINAL_ID is inherited by every child process, a
tmux server started from an hc terminal included, so it does not prove where the
caller runs. caller_inside is true only when hc confirms that terminal is live
and its program is an ancestor of this process; caller_reason says why not.

worker is supported for a running core at ` + oldestMeasuredHc + ` or newer, the oldest version
the worker verbs were checked against, and unknown otherwise. herdr_space is the
herdr-app space showing the caller's terminal, when there is one.

launch_accepts means surface launch would get past its own checks, not that the
launch will work: a launch may still start a core, and the core can refuse.
detect picks nothing; surface launch still needs --surface.

Exit 0: printed, whatever was found. Exit 2: a usage error.

  forgectl surface detect
  forgectl surface detect --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), detectTimeout)
			defer cancel()
			return reportDetect(cmd, detectSurfaces(ctx, realDetectProbes(deps, os.Getenv)), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		`print {"surfaces":[{"surface","cli_found","server","version","worker","caller_inside","terminal","caller_reason","herdr_space","launch_accepts","launch_reason"}],"launch_surface"} as JSON`)
	return cmd
}

// detectHc is the read-only hc access detect uses once a core is running.
type detectHc interface {
	CoreVersion(ctx context.Context) (string, error)
	LiveProgram(ctx context.Context, address string) (int, error)
}

// detectProbes are detect's reads, injected so each answer is testable without
// hc or herdr-app.
type detectProbes struct {
	getenv func(string) string
	// openHc resolves hc on PATH and builds the adapter; it runs nothing.
	openHc    func() (detectHc, error)
	coreState func(context.Context) hcadapter.CoreState
	ancestors func() map[int]bool
	// space finds the herdr-app space that shows a terminal, or "".
	space func(ctx context.Context, terminal string) string
}

func realDetectProbes(deps module.Deps, getenv func(string) string) detectProbes {
	return detectProbes{
		getenv: getenv,
		openHc: func() (detectHc, error) { return newHcClient() },
		coreState: func(ctx context.Context) hcadapter.CoreState {
			return hcadapter.CoreStateOf(ctx, getenv)
		},
		ancestors: resume.AncestorPids,
		space: func(ctx context.Context, terminal string) string {
			if _, err := osexec.LookPath(herdr.AppBinary); err != nil {
				return ""
			}
			ctx, cancel := context.WithTimeout(ctx, herdrSpaceTimeout)
			defer cancel()
			space, _, err := herdr.NewApp(deps.Runner).LocateTerminal(ctx, terminal)
			if err != nil {
				return "" // not shown in the window, or no window
			}
			return space
		},
	}
}

func detectSurfaces(ctx context.Context, p detectProbes) detectResult {
	hc := detectHcSurface(ctx, p)
	res := detectResult{Surfaces: []detectedSurface{hc}}
	if hc.LaunchAccepts {
		res.LaunchSurface = hc.Surface
	}
	return res
}

func detectHcSurface(ctx context.Context, p detectProbes) detectedSurface {
	s := detectedSurface{Surface: workerSurfaceHc, Server: p.coreState(ctx), Worker: workerSupportUnknown}
	client, err := p.openHc()
	s.CLIFound = !errors.Is(err, errHcNotOnPath)
	if err != nil {
		s.LaunchReason = termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
	} else if err := refuseInDrainWorker(p.getenv, "surface launch"); err != nil {
		s.LaunchReason = err.Error()
	} else {
		s.LaunchAccepts = true
	}

	own := p.getenv("HC_TERMINAL_ID")
	switch {
	case !hcadapter.ValidAddress(own):
		s.CallerReason = "HC_TERMINAL_ID names no hc terminal"
	case err != nil:
		s.CallerReason = "hc could not be asked about " + own
	case s.Server != hcadapter.CoreRunning:
		s.CallerReason = "no core was found to ask about " + own + "; an inherited HC_TERMINAL_ID proves nothing"
	}
	// From here hc runs, and only with a core already listening.
	if err != nil || s.Server != hcadapter.CoreRunning {
		return s
	}
	if v, err := client.CoreVersion(ctx); err == nil {
		s.Version = v
		if versionAtLeast(v, oldestMeasuredHc) {
			s.Worker = workerSupported
		}
	}
	if s.CallerReason != "" {
		return s
	}
	pid, err := client.LiveProgram(ctx, own)
	switch {
	case errors.Is(err, hcadapter.ErrNoTerminal):
		s.CallerReason = "the core this environment selects has no terminal " + own
	case err != nil:
		s.CallerReason = "hc did not confirm " + own + ": " + termsafe.SafeLineMax(err.Error(), maxLedgerFailureLen)
	case !p.ancestors()[pid]:
		s.CallerReason = own + "'s program is not an ancestor of this process, so HC_TERMINAL_ID was inherited from outside this terminal"
	default:
		s.CallerInside, s.Terminal = true, own
		s.Space = p.space(ctx, own)
	}
	return s
}

// versionAtLeast compares dotted numeric versions such as 0.1.21. A version it
// cannot read is not at least anything. A suffix after '-' or '+' is ignored.
func versionAtLeast(v, least string) bool {
	parse := func(s string) ([3]int, bool) {
		var out [3]int
		if i := strings.IndexAny(s, "-+"); i >= 0 {
			s = s[:i]
		}
		parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
		if len(parts) != len(out) {
			return out, false
		}
		for i, part := range parts {
			n, err := strconv.Atoi(part)
			if err != nil || n < 0 {
				return out, false
			}
			out[i] = n
		}
		return out, true
	}
	a, okA := parse(v)
	b, okB := parse(least)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func reportDetect(cmd *cobra.Command, r detectResult, asJSON bool) error {
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, r)
	}
	yes := func(b bool, no string) string {
		switch {
		case b:
			return "yes"
		case no == "":
			return "no"
		}
		return "no (" + no + ")"
	}
	var b strings.Builder
	for _, s := range r.Surfaces {
		fmt.Fprintf(&b, "%s\n", s.Surface)
		fmt.Fprintf(&b, "  cli on PATH:    %s\n", yes(s.CLIFound, ""))
		server := string(s.Server)
		if s.Version != "" {
			server += " (" + termsafe.SafeLineMax(s.Version, maxLedgerFailureLen) + ")"
		}
		fmt.Fprintf(&b, "  server:         %s\n", server)
		fmt.Fprintf(&b, "  hosts workers:  %s\n", s.Worker)
		inside := yes(s.CallerInside, s.CallerReason)
		if s.CallerInside {
			inside += ", " + s.Terminal
			if s.Space != "" {
				inside += ", herdr-app space " + termsafe.SafeLineMax(s.Space, maxLedgerFailureLen)
			}
		}
		fmt.Fprintf(&b, "  you are inside: %s\n", inside)
		fmt.Fprintf(&b, "  launch accepts: %s\n", yes(s.LaunchAccepts, s.LaunchReason))
	}
	_, err := fmt.Fprint(out, b.String())
	return err
}
