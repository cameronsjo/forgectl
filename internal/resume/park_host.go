// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package resume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// HCReader is the read-only hc access park needs; *hcadapter.Adapter has it.
type HCReader interface {
	GetJSON(ctx context.Context, target string) ([]byte, error)
	ReadText(ctx context.Context, target string) (text []byte, complete bool, err error)
}

// HCPanes finds and closes the herdr-app pane that shows an hc terminal;
// *herdr.AppClient has it.
type HCPanes interface {
	TerminalPane(ctx context.Context, terminal string) (pane string, subAgents int, err error)
	ClosePane(ctx context.Context, pane string) error
}

// SystemParkEnv is the production ParkEnv.
type SystemParkEnv struct {
	// SystemRestartEnv supplies the registry, the kernel, SIGTERM and herdr.
	SystemRestartEnv
	hc    HCReader
	panes HCPanes
}

var _ ParkEnv = SystemParkEnv{}

// NewSystemParkEnv builds the production env. hc may be nil when no hc core
// runs; sessions in its terminals are then refused.
func NewSystemParkEnv(paths Paths, runner exec.Runner, hc HCReader, panes HCPanes) SystemParkEnv {
	return SystemParkEnv{SystemRestartEnv: SystemRestartEnv{paths: paths, runner: runner}, hc: hc, panes: panes}
}

// Locate implements ParkEnv. The process's HC_TERMINAL_ID is a claim: a
// herdr 0.9 server started inside an hc terminal hands it to every pane. So hc
// is used only when it shows the session in that terminal's foreground, and
// herdr's pane list is asked otherwise.
func (e SystemParkEnv) Locate(ctx context.Context, s OutdatedSession) (ParkHost, string, error) {
	env, err := processEnv(s.Pid)
	if err != nil {
		return nil, "", fmt.Errorf("could not read which terminal it runs in: %w", err)
	}
	hcProblem := ""
	if addr := envValue(env, "HC_TERMINAL_ID"); hcadapter.ValidAddress(addr) {
		host := hcParkHost{hc: e.hc, panes: boundedPanes{e.panes}}
		switch {
		case e.hc == nil:
			hcProblem = "no hc core answers here"
		case hcSession(envValue(env, "HC_SESSION")) != hcSession(os.Getenv("HC_SESSION")):
			hcProblem = "it runs in another hc session"
		default:
			st, err := host.Pane(ctx, addr)
			if err == nil && slices.Contains(st.ForegroundPIDs, s.Pid) {
				// Agents started under this terminal can end with it.
				switch shown, agents, err := host.panes.TerminalPane(ctx, addr); {
				case err != nil:
					return nil, "", fmt.Errorf("herdr-app could not say whether agents run under it: %w", err)
				case shown == "":
					return nil, "", errors.New("no herdr-app tab shows it, so whether agents run under it is unknown")
				case agents > 0:
					return nil, "", fmt.Errorf("%d agent terminal(s) run under it", agents)
				}
				return host, addr, nil
			}
			if errors.Is(err, errReviewTerminal) {
				return nil, "", err
			}
			hcProblem = "hc does not show it in the foreground of " + addr
			if err != nil {
				hcProblem = "hc could not show terminal " + addr + " (" + clipDetail(err.Error()) + ")"
			}
		}
	}
	envPane := paneFromEnv(env)
	if envPane == "" && hcProblem != "" {
		return nil, "", errors.New(hcProblem)
	}
	list, listErr := e.ListPanes(ctx)
	if envPane == "" && isHerdrMissing(listErr) {
		return nil, "", errors.New("it is in no herdr pane or hc terminal, so an unsent draft cannot be ruled out")
	}
	r := ResolvePane(s.SessionID, envPane, list, listErr)
	switch {
	case len(r.Ambiguous) > 0:
		return nil, "", errors.New(ambiguousReason(r.Ambiguous))
	case r.Pane == "" && r.ListProblem != "":
		return nil, "", errors.New(r.ListProblem)
	case r.Pane == "":
		return nil, "", errors.New("it is in no herdr pane or hc terminal, so an unsent draft cannot be ruled out")
	}
	return herdrParkHost{e.SystemRestartEnv}, r.Pane, nil
}

// hcSession names the core an HC_SESSION value selects; unset is "default".
func hcSession(v string) string {
	if v == "" {
		return "default"
	}
	return v
}

// closeWait and closeTick bound the wait for a pane's shell to take the
// foreground back after claude exits.
const (
	closeWait = 5 * time.Second
	closeTick = 200 * time.Millisecond
)

// childPids is the seam for readChildPids (procchildren_*.go).
var childPids = readChildPids

// paneUnused waits until the pane holds only its own shell. gone means the
// pane closed by itself.
func paneUnused(ctx context.Context, host ParkHost, pane string, shellPID int) (gone bool, err error) {
	deadline := time.Now().Add(closeWait)
	for {
		st, err := host.Pane(ctx, pane)
		switch {
		case errors.Is(err, ErrPaneGone):
			return true, nil
		case err != nil:
		case st.ShellPID != shellPID:
			// herdr renumbers panes, so the id can name another one by now.
			return false, errors.New("another program owns it now")
		case !st.ShellForeground():
			err = errors.New("its shell is not back in the foreground")
		default:
			kids, kidErr := childPids(shellPID)
			switch {
			case kidErr != nil:
				err = fmt.Errorf("could not check its shell for background jobs: %w", kidErr)
			case len(kids) > 0:
				err = fmt.Errorf("its shell still runs %d other process(es)", len(kids))
			default:
				return false, nil
			}
		}
		if !time.Now().Before(deadline) {
			return false, err
		}
		if SleepContext(ctx, closeTick) != nil {
			return false, ctx.Err()
		}
	}
}

// herdrParkHost is a herdr 0.9 pane.
type herdrParkHost struct{ SystemRestartEnv }

func (h herdrParkHost) Close(ctx context.Context, pane string, shellPID int) error {
	if gone, err := paneUnused(ctx, h, pane, shellPID); gone || err != nil {
		return err
	}
	if _, err := h.runHerdr(ctx, "pane", "close", pane); err != nil && !paneNotFound(err) {
		return fmt.Errorf("herdr pane close: %w", err)
	}
	return nil
}

// boundedPanes gives each herdr-app call HerdrCallTimeout. A cancel no longer
// reaches a call made after the stop, so a hung one would hold the run, and
// the lock restart needs, for good.
type boundedPanes struct{ HCPanes }

func (b boundedPanes) TerminalPane(ctx context.Context, terminal string) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, HerdrCallTimeout)
	defer cancel()
	return b.HCPanes.TerminalPane(ctx, terminal)
}

func (b boundedPanes) ClosePane(ctx context.Context, pane string) error {
	ctx, cancel := context.WithTimeout(ctx, HerdrCallTimeout)
	defer cancel()
	return b.HCPanes.ClosePane(ctx, pane)
}

// hcParkHost is an hc terminal, shown by herdr-app.
type hcParkHost struct {
	hc    HCReader
	panes HCPanes
}

// errReviewTerminal refuses a `forgectl pr` review: resumed from the launch
// posture, it would get every tool with a pull request's text already read.
var errReviewTerminal = errors.New("it is a forgectl review; end it with `forgectl pr teardown`")

// Pane implements ParkHost from `hc get`. ErrPaneGone also covers a terminal
// whose program has exited.
func (h hcParkHost) Pane(ctx context.Context, addr string) (PaneState, error) {
	ctx, cancel := context.WithTimeout(ctx, HerdrCallTimeout)
	defer cancel()
	raw, err := h.hc.GetJSON(ctx, addr)
	if errors.Is(err, hcadapter.ErrNoTerminal) {
		return PaneState{}, ErrPaneGone
	}
	if err != nil {
		return PaneState{}, err
	}
	var t struct {
		Address    string            `json:"address"`
		State      string            `json:"state"`
		Pid        int               `json:"pid"`
		Labels     map[string]string `json:"labels"`
		Foreground *struct {
			Pid int `json:"pid"`
		} `json:"foreground"`
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.Address != addr {
		return PaneState{}, errors.New("hc get: the reply does not describe the terminal")
	}
	if t.Labels[hcadapter.LabelRole] != "" {
		return PaneState{}, errReviewTerminal
	}
	if t.State == "finished" {
		return PaneState{}, ErrPaneGone
	}
	if t.State != "live" || t.Pid <= 0 {
		return PaneState{}, errors.New("hc get: the reply names no running program")
	}
	// With no foreground program named, only the terminal's own is known.
	foreground := t.Pid
	if t.Foreground != nil && t.Foreground.Pid > 0 {
		foreground = t.Foreground.Pid
	}
	// The foreground program can be a child claude started, so its ancestors
	// count too. A nested claude's foreground is its parent, never itself.
	st := PaneState{NoLabel: true, ShellPID: t.Pid, ForegroundPGID: foreground}
	for pid := range ancestorsOf(foreground, parentPid) {
		st.ForegroundPIDs = append(st.ForegroundPIDs, pid)
	}
	return st, nil
}

// Screen implements ParkHost. The text is parsed, never printed.
func (h hcParkHost) Screen(ctx context.Context, addr string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, HerdrCallTimeout)
	defer cancel()
	text, complete, err := h.hc.ReadText(ctx, addr)
	if err != nil {
		return "", err
	}
	if !complete {
		return "", errors.New("hc read: the screen came back cut")
	}
	return string(text), nil
}

func (h hcParkHost) Close(ctx context.Context, addr string, shellPID int) error {
	// A terminal whose program exited can still have a pane showing it.
	ended, err := paneUnused(ctx, h, addr, shellPID)
	if err != nil {
		return err
	}
	pane, agents, err := h.panes.TerminalPane(ctx, addr)
	switch {
	case err != nil:
		return err
	case agents > 0:
		return fmt.Errorf("%d agent terminal(s) run under it", agents)
	case pane == "" && ended:
		return nil
	case pane == "":
		return errors.New("no herdr-app tab shows it, and its shell still runs")
	}
	return h.panes.ClosePane(ctx, pane)
}
