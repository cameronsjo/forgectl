// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package schedule

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

const (
	// AgentLabel is the LaunchAgent's label.
	AgentLabel = "local.forgectl.schedule"
	// AgentUnit is the systemd unit's name, without its suffix.
	AgentUnit = "forgectl-schedule"
)

// ErrNoAgent reports a system with neither launchd nor systemd support here.
var ErrNoAgent = errors.New("the schedule agent installs only on macOS (launchd) and Linux (systemd); elsewhere, run `forgectl schedule tick` every few minutes from your own scheduler")

// Agent is this machine's one scheduler entry.
type Agent struct {
	GOOS   string
	Runner exec.Runner
	UID    int
	Home   string
	// ConfigHome is where systemd looks for user units: $XDG_CONFIG_HOME, or
	// ~/.config.
	ConfigHome string
	// XDGConfigHome is that variable when it was set. forgectl's own config
	// directory depends on it, and the agent does not inherit it.
	XDGConfigHome string
	// Program is the forgectl binary the agent runs; only install needs it.
	Program string
	Store   Store
}

// DefaultAgent is this machine's agent, with Program left for install to set.
func DefaultAgent(runner exec.Runner) (Agent, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Agent{}, err
	}
	dir, err := config.ScheduleDir()
	if err != nil {
		return Agent{}, err
	}
	a := Agent{
		GOOS: runtime.GOOS, Runner: runner, UID: os.Getuid(), Home: home,
		ConfigHome: filepath.Join(home, ".config"), XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		Store: Store{Dir: dir},
	}
	if a.XDGConfigHome != "" {
		a.ConfigHome = a.XDGConfigHome
	}
	return a, nil
}

// AgentStatus is whether the agent is in place.
type AgentStatus struct {
	Kind      string `json:"kind"` // "launchd", "systemd", or "none"
	Installed bool   `json:"installed"`
	Loaded    bool   `json:"loaded"`
	Path      string `json:"path"`
}

// Supported reports whether this system can have an agent at all.
func (s AgentStatus) Supported() bool { return s.Kind != "none" }

// Working reports whether jobs will run by themselves.
func (s AgentStatus) Working() bool { return s.Installed && s.Loaded }

func (a Agent) launchAgentsDir() string { return filepath.Join(a.Home, "Library", "LaunchAgents") }
func (a Agent) unitPath(suffix string) string {
	return filepath.Join(a.ConfigHome, "systemd", "user", AgentUnit+suffix)
}

func (a Agent) launchctl() resume.Launchctl {
	return resume.Launchctl{Runner: a.Runner, UID: a.UID}
}

// Status reads the agent's state and changes nothing.
func (a Agent) Status(ctx context.Context) AgentStatus {
	switch a.GOOS {
	case "darwin":
		st := resume.ReadAgentStatus(ctx, a.launchAgentsDir(), AgentLabel, a.launchctl())
		return AgentStatus{Kind: "launchd", Installed: st.Installed, Loaded: st.Loaded, Path: st.PlistPath}
	case "linux":
		st := AgentStatus{Kind: "systemd", Path: a.unitPath(".timer")}
		_, err := os.Lstat(st.Path)
		st.Installed = err == nil
		if st.Installed {
			_, err = a.Runner.Run(ctx, "systemctl", "--user", "is-active", AgentUnit+".timer")
			st.Loaded = err == nil
		}
		return st
	}
	return AgentStatus{Kind: "none"}
}

// Path is the PATH jobs run with, from the agent and by hand. The agent inherits none, and baking in the
// installing shell's would carry over whatever that shell had, so it is the
// usual places for a user's own tools and then the system's.
func (a Agent) Path() string {
	return resume.AgentPATH(filepath.Join(a.Home, ".local", "bin"), filepath.Join(a.Home, "bin"),
		"/opt/homebrew/bin", "/usr/local/bin", filepath.Dir(a.Program))
}

func (a Agent) launchdSpec() resume.AgentSpec {
	return resume.AgentSpec{
		Label:      AgentLabel,
		Program:    a.Program,
		Args:       []string{"schedule", "tick"},
		Env:        map[string]string{"PATH": a.Path()},
		WorkingDir: a.Store.Dir,
		LogPath:    a.Store.AgentLogPath(),
		Interval:   int(config.ScheduleTick.Seconds()),
	}
}

// File is one file install writes.
type File struct {
	Path string
	Data []byte
}

// Files renders what Install writes.
func (a Agent) Files() ([]File, error) {
	switch a.GOOS {
	case "darwin":
		data, err := resume.RenderAgentPlist(a.launchdSpec())
		return []File{{resume.AgentPlistPath(a.launchAgentsDir(), AgentLabel), data}}, err
	case "linux":
		return a.units()
	}
	return nil, ErrNoAgent
}

func (a Agent) units() ([]File, error) {
	program, err := unitQuote(a.Program)
	if err != nil {
		return nil, err
	}
	env := []string{"PATH=" + a.Path()}
	if a.XDGConfigHome != "" {
		env = append(env, "XDG_CONFIG_HOME="+a.XDGConfigHome)
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=Run the due forgectl schedule jobs\n\n[Service]\nType=oneshot\n")
	for _, e := range env {
		q, err := unitQuote(e)
		if err != nil {
			return nil, err
		}
		b.WriteString("Environment=" + q + "\n")
	}
	// ":" turns off $ expansion in the command line. KillMode=mixed sends
	// SIGTERM to forgectl alone, which stops the job and records it.
	b.WriteString("ExecStart=:" + program + " schedule tick\nKillMode=mixed\nNice=10\n")
	timer := fmt.Sprintf("[Unit]\nDescription=Look for due forgectl schedule jobs\n\n[Timer]\nOnCalendar=*:0/%d\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n",
		int(config.ScheduleTick.Minutes()))
	return []File{{a.unitPath(".service"), []byte(b.String())}, {a.unitPath(".timer"), []byte(timer)}}, nil
}

// unitQuote quotes one word of a systemd unit file.
func unitQuote(s string) (string, error) {
	if strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", fmt.Errorf("%s holds a control character", termsafe.QuotePath(s))
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s) + `"`, nil
}

// Install puts the agent in place. The same agent, already loaded, is left
// alone.
func (a Agent) Install(ctx context.Context) (resume.InstallOutcome, error) {
	if a.GOOS == "darwin" {
		return resume.InstallAgent(ctx, a.launchAgentsDir(), a.launchdSpec(), a.launchctl())
	}
	files, err := a.Files()
	if err != nil {
		return "", err
	}
	same, existed := true, false
	for _, f := range files {
		old, err := os.ReadFile(f.Path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", termsafe.Error(err)
		}
		existed = existed || err == nil
		same = same && err == nil && bytes.Equal(old, f.Data)
	}
	if same && a.Status(ctx).Loaded {
		return resume.InstallUnchanged, nil
	}
	for _, f := range files {
		if err := WriteFile(f.Path, f.Data, 0o644); err != nil {
			return "", err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", AgentUnit + ".timer"}, {"restart", AgentUnit + ".timer"}} {
		if err := a.systemctl(ctx, args...); err != nil {
			return "", err
		}
	}
	if existed {
		return resume.InstallUpdated, nil
	}
	return resume.InstallCreated, nil
}

// Uninstall unloads and removes the agent, and reports whether there was one.
func (a Agent) Uninstall(ctx context.Context) (bool, error) {
	switch a.GOOS {
	case "darwin":
		return resume.UninstallAgent(ctx, a.launchAgentsDir(), AgentLabel, a.launchctl())
	case "linux":
	default:
		return false, ErrNoAgent
	}
	timer, service := a.unitPath(".timer"), a.unitPath(".service")
	if _, err := os.Lstat(timer); err == nil {
		if err := a.systemctl(ctx, "disable", "--now", AgentUnit+".timer"); err != nil {
			return false, err
		}
	}
	did := false
	for _, p := range []string{timer, service} {
		err := os.Remove(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return did, termsafe.Error(err)
		}
		did = did || err == nil
	}
	if did {
		return true, a.systemctl(ctx, "daemon-reload")
	}
	return false, nil
}

func (a Agent) systemctl(ctx context.Context, args ...string) error {
	_, err := a.Runner.Run(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return err // it names the command
}
