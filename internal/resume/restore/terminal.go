// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package restore plans and applies `forgectl resume restore`: it finds the
// agent sessions (Claude Code, Codex, Pi, agy) whose hc terminals were killed,
// lost, or reset to a login shell by a core restart, drops the ones still
// running elsewhere, and reopens the rest in herdr-app with argv from a fixed
// table.
//
// The planner (Plan) is a pure function of the terminals hc reports, the
// in-flight markers, and the clock. Every value it reads from a label is
// untrusted: any hc client can write one, so session ids must be canonical
// UUIDs, cwds pass CheckCwd, and argv never contains label text other than a
// validated session id.
package restore

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/procstart"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// Harness kinds, in the order reports list them.
var Harnesses = []string{"claude", "codex", "pi", "agy"}

// hc terminal states and finish reasons this package acts on.
const (
	stateLive     = "live"
	stateFinished = "finished"
)

// Terminal is the part of an hc terminal a restore reads: `hc ls --all` for
// the list and the agent column, `hc get` for the rest.
type Terminal struct {
	Address    string
	State      string
	Reason     string
	Cwd        string
	Argv       []string
	Foreground []string
	// Agent is hc ls's program column ("claude-code", "codex", "pi",
	// "antigravity", "zsh", ...).
	Agent      string
	Labels     map[string]string
	CreatedMS  int64
	FinishedMS int64
	StatusMS   int64
	// PID is the terminal's own process (hc get's pid).
	PID int
	// ProcStart is PID's start time and CoreStart the start time of the hc
	// core that reported the terminal, both as procstart.Of reads them, and
	// CoreStartMS the core's start in Unix milliseconds; 0 when unknown. The
	// collector fills them for a terminal reset to a shell.
	ProcStart, CoreStart, CoreStartMS int64
}

type listReply struct {
	Terminals []struct {
		Address string `json:"address"`
		Agent   string `json:"agent"`
		State   string `json:"state"`
	} `json:"terminals"`
}

// ListEntry is one row of `hc ls --all --json`.
type ListEntry struct {
	Address, Agent, State string
}

// DecodeList reads `hc ls --all --json`. Rows whose address is not a local
// hc address (another machine's, or malformed) are dropped.
func DecodeList(raw []byte) ([]ListEntry, error) {
	var r listReply
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("hc ls is not the JSON forgectl reads: %w", err)
	}
	out := make([]ListEntry, 0, len(r.Terminals))
	for _, t := range r.Terminals {
		if !hcadapter.ValidAddress(t.Address) {
			continue
		}
		out = append(out, ListEntry{Address: t.Address, Agent: t.Agent, State: t.State})
	}
	return out, nil
}

type getReply struct {
	Address    string            `json:"address"`
	State      string            `json:"state"`
	Reason     *string           `json:"reason"`
	Cwd        string            `json:"cwd"`
	Argv       []string          `json:"argv"`
	CreatedMS  int64             `json:"created_ms"`
	FinishedMS *int64            `json:"finished_ms"`
	StatusMS   *int64            `json:"status_ms"`
	Labels     map[string]string `json:"labels"`
	PID        *int              `json:"pid"`
	Foreground *struct {
		Argv []string `json:"argv"`
	} `json:"foreground"`
}

// DecodeGet reads `hc get --json` for one terminal.
func DecodeGet(raw []byte) (Terminal, error) {
	var g getReply
	if err := json.Unmarshal(raw, &g); err != nil {
		return Terminal{}, fmt.Errorf("hc get is not the JSON forgectl reads: %w", err)
	}
	if !hcadapter.ValidAddress(g.Address) || (g.State != stateLive && g.State != stateFinished) {
		return Terminal{}, errors.New("hc get names no local terminal in a known state")
	}
	t := Terminal{Address: g.Address, State: g.State, Cwd: g.Cwd, Argv: g.Argv, CreatedMS: g.CreatedMS, Labels: g.Labels}
	if g.Reason != nil {
		t.Reason = *g.Reason
	}
	if g.FinishedMS != nil {
		t.FinishedMS = *g.FinishedMS
	}
	if g.StatusMS != nil {
		t.StatusMS = *g.StatusMS
	}
	if g.Foreground != nil {
		t.Foreground = g.Foreground.Argv
	}
	if g.PID != nil {
		t.PID = *g.PID
	}
	return t, nil
}

// Label keys herdr writes on the terminals it shows.
const (
	labelTranscript = "transcript_path"
	labelWhere      = "where"
	labelSpace      = "herdr.space"
	labelTab        = "herdr.tab"
)

// Identity is the harness session a terminal carries, and the restore state
// recorded for that session on it.
type Identity struct {
	Kind, Session, State string
}

// Identity reads the terminal's harness session: agent.kind and
// agent.session when both are valid, else the session id herdr's
// transcript_path label names for Claude Code (its file name stem). The
// agent.state label counts only when agent.session names the same session,
// so a mark left by an earlier session in the terminal never hides a later
// one.
func (t Terminal) Identity() (Identity, bool) {
	agent := hcadapter.ParseAgentLabels(t.Labels)
	var id Identity
	switch {
	case agent.Kind == "claude":
		if s, ok := transcriptSession(t.Labels[labelTranscript]); ok {
			id = Identity{Kind: "claude", Session: s}
		} else if hcadapter.ValidHarnessSession(agent.Session) {
			id = Identity{Kind: "claude", Session: agent.Session}
		}
	case agent.Kind != "" && hcadapter.ValidHarnessSession(agent.Session):
		id = Identity{Kind: agent.Kind, Session: agent.Session}
	default:
		if s, ok := transcriptSession(t.Labels[labelTranscript]); ok {
			id = Identity{Kind: "claude", Session: s}
		}
	}
	if id.Session == "" {
		return Identity{}, false
	}
	if agent.Session == id.Session {
		id.State = agent.State
	}
	return id, true
}

// transcriptSession is the session id a Claude Code transcript path names:
// its file name without ".jsonl", when that is a canonical UUID.
func transcriptSession(path string) (string, bool) {
	if path == "" || !strings.HasSuffix(path, ".jsonl") {
		return "", false
	}
	s := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	return s, hcadapter.ValidHarnessSession(s)
}

// agentColumn maps hc ls's program column to a harness kind.
var agentColumn = map[string]string{
	"claude-code": "claude",
	"codex":       "codex",
	"pi":          "pi",
	"antigravity": "agy",
}

// RunningKind is the harness a live terminal's foreground program is, or ""
// when it runs none (a shell, another program) or the terminal finished.
func (t Terminal) RunningKind() string {
	if t.State != stateLive {
		return ""
	}
	if len(t.Foreground) > 0 {
		base := strings.TrimPrefix(filepath.Base(t.Foreground[0]), "-")
		// An npm-installed harness can show as "node <path>/codex[.js] ...".
		if base == "node" && len(t.Foreground) > 1 {
			base = strings.TrimSuffix(filepath.Base(t.Foreground[1]), ".js")
		}
		for _, k := range Harnesses {
			if base == k {
				return k
			}
		}
		if shells[base] {
			return ""
		}
	}
	return agentColumn[t.Agent]
}

// RunningSessions are the session ids a live terminal running a harness
// carries: its identity labels (when they name the harness it runs) and an id
// in the foreground argv (--resume, --session, --conversation, or codex's
// "resume <id>").
func (t Terminal) RunningSessions() []string {
	kind := t.RunningKind()
	if kind == "" {
		return nil
	}
	var out []string
	if id, ok := t.Identity(); ok && id.Kind == kind {
		out = append(out, id.Session)
	}
	return append(out, argvSessions(t.Foreground)...)
}

// sessionFlags take the session id as their value.
var sessionFlags = map[string]bool{"--resume": true, "-r": true, "--session": true, "--conversation": true}

func argvSessions(argv []string) []string {
	var out []string
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if k, v, ok := strings.Cut(a, "="); ok && sessionFlags[k] {
			if hcadapter.ValidHarnessSession(v) {
				out = append(out, v)
			}
			continue
		}
		if (sessionFlags[a] || a == "resume") && i+1 < len(argv) && hcadapter.ValidHarnessSession(argv[i+1]) {
			out = append(out, argv[i+1])
			i++
		}
	}
	return out
}

// shells are the login shells hc starts in a kept terminal after a restart.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "nu": true, "dash": true, "ksh": true}

// ResetToShell reports the reboot signal: a live terminal whose program hc
// replaced with a login shell ([shell, "-l"]) when its core restarted, and
// whose foreground is not a harness.
func (t Terminal) ResetToShell() bool {
	if t.State != stateLive || len(t.Argv) != 2 || t.Argv[1] != "-l" {
		return false
	}
	return shells[filepath.Base(t.Argv[0])] && t.RunningKind() == ""
}

// RestartSlack is how close to the core's start a reset shell must have
// started for the reset to count as the core's doing.
const RestartSlack = time.Minute

// RestartedWithCore reports evidence that a core restart, not a harness that
// exited normally, left this terminal at a login shell. A harness started
// from a shell prompt leaves the same labelled [shell, "-l"] terminal behind
// when it exits normally. A core that starts gives every kept terminal a new
// login shell and keeps its creation time, so the evidence is both: the
// terminal was made at least RestartSlack before this core started, and its
// shell started within RestartSlack of the core.
func (t Terminal) RestartedWithCore() bool {
	return t.ResetToShell() && t.CreatedMS > 0 && t.CoreStartMS > 0 &&
		t.CreatedMS+RestartSlack.Milliseconds() <= t.CoreStartMS &&
		procstart.Near(t.ProcStart, t.CoreStart, RestartSlack)
}

// Closed reports the close signal: a finished terminal hc ended by a kill or
// lost with its core.
func (t Terminal) Closed() bool {
	return t.State == stateFinished && (t.Reason == "killed" || t.Reason == "lost")
}

// LastSeen is when the session was last known to run: the finish time, else
// the last status change, else the creation time.
func (t Terminal) LastSeen() time.Time {
	for _, ms := range []int64{t.FinishedMS, t.StatusMS, t.CreatedMS} {
		if ms > 0 {
			return time.UnixMilli(ms)
		}
	}
	return time.Time{}
}

// Location is where herdr-app last showed a terminal.
type Location struct {
	SpaceID, TabID     string
	SpaceName, TabName string
}

// Location reads the herdr.space and herdr.tab ids and the names in the
// "where" label ("Space / Tab"). The names are display text and only name a
// space or tab that has to be made again; ids are what match.
func (t Terminal) Location() Location {
	var l Location
	if v := t.Labels[labelSpace]; validLabelID("sp", v) {
		l.SpaceID = v
	}
	if v := t.Labels[labelTab]; validLabelID("tb", v) {
		l.TabID = v
	}
	if w := t.Labels[labelWhere]; w != "" {
		space, tab, _ := strings.Cut(w, " / ")
		l.SpaceName, l.TabName = cleanName(space), cleanName(tab)
	}
	return l
}

func validLabelID(prefix, s string) bool {
	if !strings.HasPrefix(s, prefix) || len(s) <= len(prefix) || len(s) > 64 {
		return false
	}
	for _, r := range s[len(prefix):] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
