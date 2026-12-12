// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/herdrapp"
)

// RestoredSpace names the space sessions with no recorded location open in.
const RestoredSpace = "restored"

// Default confirmation timing: the first look after ConfirmAfter, then one
// a second until ConfirmTries looks have been made.
const (
	defaultConfirmAfter = 5 * time.Second
	defaultConfirmTries = 4
	confirmSpacing      = time.Second
)

// Window is the herdr-app surface Apply opens sessions with.
type Window interface {
	Layout(ctx context.Context) (herdrapp.Layout, error)
	NewSpace(ctx context.Context, name, folder, tab string, argv []string) (herdrapp.Placed, error)
	NewTab(ctx context.Context, space, name, folder string, argv []string) (herdrapp.Placed, error)
	Split(ctx context.Context, pane string, argv []string) (herdrapp.Placed, error)
}

// Core is the hc surface Apply confirms and labels with.
type Core interface {
	Get(ctx context.Context, addr string) (Terminal, error)
	Mark(ctx context.Context, addr string, id Identity) error
}

// ApplyEnv is everything Apply touches.
type ApplyEnv struct {
	Window  Window
	Core    Core
	Markers Markers
	Now     func() time.Time
	Sleep   func(ctx context.Context, d time.Duration) error
	// ConfirmAfter and ConfirmTries override the confirmation timing; zero
	// takes the defaults.
	ConfirmAfter time.Duration
	ConfirmTries int
}

// Result is what happened to one row.
type Result struct {
	Row      Row
	Action   string
	Reason   string
	Space    string
	Tab      string
	Terminal string
}

type launched struct {
	idx    int
	kind   string
	placed herdrapp.Placed
}

// Apply opens every row in rows (the operator's selection) and reports one
// Result per row, in order. A row that is not restorable is reported as
// refused or skipped-live and nothing runs for it. Rows that shared an old
// tab come back as one tab: the first opens it, the rest split into it when
// they share its cwd (a split starts in the pane's folder), else open a tab
// of the same name beside it. After ConfirmAfter each new terminal must be
// running its harness; a confirmed session's old terminals are labelled
// agent.state=restored and the new one carries the session's labels.
func Apply(ctx context.Context, env ApplyEnv, rows []Row) []Result {
	if env.Now == nil {
		env.Now = time.Now
	}
	results := make([]Result, len(rows))
	for i, r := range rows {
		results[i] = Result{Row: r, Action: r.Action, Reason: r.Reason}
	}
	var todo []int
	for i, r := range rows {
		if r.Restorable() {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return results
	}
	layout, err := env.Window.Layout(ctx)
	if err != nil {
		for _, i := range todo {
			results[i].Action, results[i].Reason = ActionFailed, err.Error()
		}
		return results
	}

	spaces := map[string]string{} // space key -> space id this run made or found
	var started []launched
	for _, g := range groupByTab(rows, todo) {
		first := rows[g[0]]
		key, spaceID := findSpace(layout, first)
		if id, ok := spaces[key]; ok && spaceID == "" {
			spaceID = id
		}
		var anchorPane, anchorCwd, anchorTab string
		for _, i := range g {
			r := rows[i]
			if err := env.Markers.Set(r.Kind, r.Session, env.Now()); err != nil {
				results[i].Action, results[i].Reason = ActionFailed, err.Error()
				continue
			}
			var placed herdrapp.Placed
			switch {
			case anchorPane != "" && r.Cwd == anchorCwd:
				placed, err = env.Window.Split(ctx, anchorPane, r.Argv)
				placed.Space, placed.Tab = spaceID, anchorTab
			case spaceID == "":
				placed, err = env.Window.NewSpace(ctx, spaceName(first), r.Cwd, r.Location.TabName, r.Argv)
			default:
				placed, err = env.Window.NewTab(ctx, spaceID, r.Location.TabName, r.Cwd, r.Argv)
			}
			if err != nil {
				env.Markers.Clear(r.Kind, r.Session) // nothing started
				results[i].Action, results[i].Reason = ActionFailed, err.Error()
				continue
			}
			if spaceID == "" && placed.Space != "" {
				spaceID = placed.Space
				spaces[key] = spaceID
			}
			results[i].Space, results[i].Tab, results[i].Terminal = placed.Space, placed.Tab, placed.Terminal
			if anchorPane == "" {
				anchorCwd, anchorTab = r.Cwd, placed.Tab
				if l, err := env.Window.Layout(ctx); err == nil {
					anchorPane, _ = l.PaneOf(placed.Terminal)
				}
			}
			started = append(started, launched{idx: i, kind: r.Kind, placed: placed})
		}
	}
	confirm(ctx, env, rows, results, started)
	return results
}

// confirm waits, then checks each new terminal's foreground, and labels.
func confirm(ctx context.Context, env ApplyEnv, rows []Row, results []Result, started []launched) {
	if len(started) == 0 {
		return
	}
	after, tries := env.ConfirmAfter, env.ConfirmTries
	if after <= 0 {
		after = defaultConfirmAfter
	}
	if tries <= 0 {
		tries = defaultConfirmTries
	}
	sleep := env.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	pending := started
	wait := after
	for try := 0; try < tries && len(pending) > 0; try++ {
		if err := sleep(ctx, wait); err != nil {
			break
		}
		wait = confirmSpacing
		var still []launched
		for _, l := range pending {
			t, err := env.Core.Get(ctx, l.placed.Terminal)
			if err != nil || t.RunningKind() != l.kind {
				still = append(still, l)
				continue
			}
			resumed(ctx, env, rows[l.idx], &results[l.idx])
		}
		pending = still
	}
	for _, l := range pending {
		results[l.idx].Action = ActionFailed
		results[l.idx].Reason = fmt.Sprintf("%s is not running in %s after the wait; check that terminal before restoring again", l.kind, l.placed.Terminal)
	}
}

func resumed(ctx context.Context, env ApplyEnv, r Row, res *Result) {
	res.Action, res.Reason = ActionResumed, ""
	env.Markers.Clear(r.Kind, r.Session)
	var notes []string
	if err := env.Core.Mark(ctx, res.Terminal, Identity{Kind: r.Kind, Session: r.Session}); err != nil {
		notes = append(notes, "could not label "+res.Terminal)
	}
	for _, src := range r.Sources {
		if err := env.Core.Mark(ctx, src, Identity{Kind: r.Kind, Session: r.Session, State: "restored"}); err != nil {
			notes = append(notes, "could not label "+src+" restored")
		}
	}
	res.Reason = strings.Join(notes, "; ")
}

// Dismiss labels every source terminal of each row agent.state=dismissed, so
// later restores stop offering the session.
func Dismiss(ctx context.Context, core Core, rows []Row) []Result {
	out := make([]Result, len(rows))
	for i, r := range rows {
		out[i] = Result{Row: r, Action: ActionDismissed}
		for _, src := range r.Sources {
			if err := core.Mark(ctx, src, Identity{Kind: r.Kind, Session: r.Session, State: "dismissed"}); err != nil {
				out[i].Action, out[i].Reason = ActionFailed, "could not label "+src+" dismissed: "+err.Error()
			}
		}
	}
	return out
}

// groupByTab groups row indexes by their old herdr tab id, in first-seen
// order. A row with no tab id is a group of its own.
func groupByTab(rows []Row, idx []int) [][]int {
	var out [][]int
	at := map[string]int{}
	for _, i := range idx {
		tab := rows[i].Location.TabID
		if tab == "" {
			out = append(out, []int{i})
			continue
		}
		if g, ok := at[tab]; ok {
			out[g] = append(out[g], i)
			continue
		}
		at[tab] = len(out)
		out = append(out, []int{i})
	}
	return out
}

// spaceName is the name a space made for r gets.
func spaceName(r Row) string {
	if r.Location.SpaceName != "" {
		return r.Location.SpaceName
	}
	return RestoredSpace
}

// findSpace returns the key a space for r is cached under and, when the
// window has one to reuse, its id: the old space itself when it is still
// open, else a local space with the same name whose folder holds r's cwd
// (any folder for the restored space).
func findSpace(l herdrapp.Layout, r Row) (key, id string) {
	if s, ok := l.Space(r.Location.SpaceID); ok && r.Location.SpaceID != "" && s.Local() {
		return "id:" + s.ID, s.ID
	}
	name := spaceName(r)
	key = "name:" + name
	for _, s := range l.Spaces {
		if !s.Local() || s.Name != name || !herdrapp.ValidSpaceID(s.ID) {
			continue
		}
		if name == RestoredSpace || within(r.Cwd, s.Folder) {
			return key, s.ID
		}
	}
	return key, ""
}

func within(p, dir string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	dir = filepath.Clean(dir)
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+string(filepath.Separator))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
