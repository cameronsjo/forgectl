// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"fmt"
	"sort"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// Plan actions. Audit lines add resumed, failed and dismissed.
const (
	ActionRestore     = "restore"
	ActionSkippedLive = "skipped-live"
	ActionRefused     = "refused"
	ActionResumed     = "resumed"
	ActionFailed      = "failed"
	ActionDismissed   = "dismissed"
)

// FreshWindow is how old a session can be and still start selected.
const FreshWindow = 24 * time.Hour

// InFlightWindow is how long an in-flight marker counts the session as live.
const InFlightWindow = 2 * time.Minute

// Launch is how one session would start: its argv and cwd, and the
// permission mode the harness will run in (display only).
type Launch struct {
	Argv []string
	Cwd  string
	Mode string
}

// LaunchFunc resolves a session's launch. Claude Code goes through forgectl
// resume's resolver; the rest through HarnessArgv. An error refuses the row.
type LaunchFunc func(kind, session, cwd string) (Launch, error)

// Inputs is everything Plan reads.
type Inputs struct {
	Terminals []Terminal
	Now       time.Time
	// InFlight maps Key(kind, session) to when a restore started it.
	InFlight map[string]time.Time
	Launch   LaunchFunc
	// CheckCwd vets the recorded cwd (CheckCwd in production).
	CheckCwd func(string) error
}

// Row is one session the plan found.
type Row struct {
	Kind    string `json:"harness"`
	Session string `json:"session"`
	// Terminal is the newest hc terminal that ran the session; Sources is
	// every candidate terminal for it, labelled together when it is
	// restored or dismissed.
	Terminal string        `json:"terminal"`
	Sources  []string      `json:"sources"`
	Cwd      string        `json:"cwd"`
	Argv     []string      `json:"argv,omitempty"`
	Mode     string        `json:"permission_mode,omitempty"`
	Location Location      `json:"-"`
	LastSeen time.Time     `json:"last_seen"`
	Age      time.Duration `json:"-"`
	// Signal is why it is a candidate: "closed" (killed or lost),
	// "restarted" (reset to a login shell by a core restart) or "shell" (a
	// labelled login shell with no sign of a core restart).
	Signal string `json:"signal"`
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
	// Note is why a restorable row starts unselected, when it is not age.
	Note string `json:"note,omitempty"`
	// Selected is the picker's starting state: restorable, fresh and noted
	// with nothing.
	Selected bool `json:"selected"`
}

// Key names one harness session.
func Key(kind, session string) string { return kind + "-" + session }

// Restorable reports whether a row may be applied.
func (r Row) Restorable() bool { return r.Action == ActionRestore }

// Plan decides what a restore does. It is pure: the same inputs give the same
// rows, sorted by space, tab, harness and session.
func Plan(in Inputs) []Row {
	live := map[string]string{}
	for _, t := range in.Terminals {
		kind := t.RunningKind()
		for _, s := range t.RunningSessions() {
			if _, seen := live[Key(kind, s)]; !seen {
				live[Key(kind, s)] = t.Address
			}
		}
	}

	type group struct {
		id      Identity
		newest  Terminal
		signal  string
		sources []string
	}
	groups := map[string]*group{}
	var order []string
	for _, t := range in.Terminals {
		if !hcadapter.ValidAddress(t.Address) {
			continue
		}
		id, ok := t.Identity()
		if !ok || id.State != "" {
			continue // ended, restored and dismissed sessions are done
		}
		signal := ""
		switch {
		case t.Closed():
			signal = "closed"
		case t.RestartedWithCore():
			signal = "restarted"
		case t.ResetToShell():
			signal = "shell"
		default:
			continue
		}
		k := Key(id.Kind, id.Session)
		g, ok := groups[k]
		if !ok {
			g = &group{id: id}
			groups[k] = g
			order = append(order, k)
		}
		g.sources = append(g.sources, t.Address)
		if g.newest.Address == "" || t.LastSeen().After(g.newest.LastSeen()) {
			g.newest, g.signal = t, signal
		}
	}

	rows := make([]Row, 0, len(order))
	for _, k := range order {
		g := groups[k]
		t := g.newest
		sort.Strings(g.sources)
		r := Row{
			Kind: g.id.Kind, Session: g.id.Session, Terminal: t.Address, Sources: g.sources,
			Cwd: t.Cwd, Location: t.Location(), LastSeen: t.LastSeen(), Signal: g.signal,
		}
		if !r.LastSeen.IsZero() {
			r.Age = in.Now.Sub(r.LastSeen)
		}
		r.Action, r.Reason = decide(in, live, k, &r)
		if r.Signal == "shell" {
			r.Note = "may have exited normally: no sign of a core restart since its shell started"
		}
		r.Selected = r.Action == ActionRestore && r.Age <= FreshWindow && r.Note == ""
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Location.SpaceName != b.Location.SpaceName {
			return a.Location.SpaceName < b.Location.SpaceName
		}
		if a.Location.TabID != b.Location.TabID {
			return a.Location.TabID < b.Location.TabID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Session < b.Session
	})
	return rows
}

// Recheck keeps the chosen rows a plan made later still allows, so a run
// whose picker waited while another run restored the same session starts
// nothing for it. Each kept row is the fresh plan's (its sources, argv and cwd
// as hc reports them now). A restore keeps only fresh rows that are
// restorable; a dismiss keeps any fresh row that is not running. Every other
// chosen row comes back as a result: the fresh row's action and reason, or
// skipped-live when the fresh plan no longer offers the session at all.
func Recheck(chosen, fresh []Row, dismiss bool) (keep []Row, skipped []Result) {
	now := make(map[string]Row, len(fresh))
	for _, r := range fresh {
		now[Key(r.Kind, r.Session)] = r
	}
	for _, r := range chosen {
		f, ok := now[Key(r.Kind, r.Session)]
		switch {
		case !ok:
			skipped = append(skipped, Result{Row: r, Action: ActionSkippedLive, Reason: "no longer offered: restored, ended or dismissed since the plan"})
		case f.Restorable() || (dismiss && f.Action != ActionSkippedLive):
			keep = append(keep, f)
		default:
			skipped = append(skipped, Result{Row: f, Action: f.Action, Reason: f.Reason})
		}
	}
	return keep, skipped
}

// decide is one row's action. It fills r.Argv, r.Cwd and r.Mode when the row
// is restorable.
func decide(in Inputs, live map[string]string, key string, r *Row) (action, reason string) {
	if addr, ok := live[key]; ok {
		return ActionSkippedLive, "running in " + addr
	}
	if at, ok := in.InFlight[key]; ok && in.Now.Sub(at) < InFlightWindow && in.Now.Sub(at) >= 0 {
		return ActionSkippedLive, fmt.Sprintf("a restore started it %ds ago", int(in.Now.Sub(at).Seconds()))
	}
	if in.CheckCwd == nil || in.Launch == nil {
		return ActionRefused, "no cwd check or launch table"
	}
	if err := in.CheckCwd(r.Cwd); err != nil {
		return ActionRefused, err.Error()
	}
	l, err := in.Launch(r.Kind, r.Session, r.Cwd)
	if err != nil {
		return ActionRefused, err.Error()
	}
	if len(l.Argv) == 0 || l.Cwd != r.Cwd {
		return ActionRefused, "the launch resolved another cwd than the one recorded"
	}
	r.Argv, r.Mode = l.Argv, l.Mode
	return ActionRestore, ""
}
