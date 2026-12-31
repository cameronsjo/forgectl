package tui

import (
	"fmt"
	"io"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/cameronsjo/forgectl/internal/theme"
)

// rowItem is a list item that knows how to render itself in one line, with the
// width and theme styles supplied by the delegate. Single-line rows keep the lists readable at ~40 columns
// (iPhone/Termius).
type rowItem interface {
	list.Item
	render(index int, selected bool, width, col int, s theme.Styles) string
}

// itemDelegate renders rowItems. Height 1 / spacing 0 → compact, mobile-first.
// Hub and leaf rows lay out against the list's width and align their
// descriptions on col, the name column (hubNameColumn), which the model
// computes when the list's items or size change rather than once per row.
type itemDelegate struct {
	col    int
	styles theme.Styles
}

func (d itemDelegate) Height() int                         { return 1 }
func (d itemDelegate) Spacing() int                        { return 0 }
func (d itemDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }
func (d itemDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	if ri, ok := item.(rowItem); ok {
		// w is Bubble Tea's list renderer writing into an in-memory buffer, not
		// a real sink — a write failure here isn't actionable, and Render's
		// signature (no error return) gives nothing to propagate it to anyway.
		_, _ = fmt.Fprint(w, ri.render(index, index == m.Index(), m.Width(), d.col, d.styles))
	}
}

// cursor + number prefix shared by every row: the row's position, 1-9.
func leader(index int, selected bool, s theme.Styles) string {
	key := 0
	if index < 9 {
		key = index + 1
	}
	return keyLeader(key, index, selected, s)
}

// leaderWidth is how many cells leader and keyLeader draw.
const leaderWidth = 3

// keyLeader is leader for a row whose jump key is fixed rather than its
// position (the hub's top screen); key 0 draws no number, and a negative key
// falls back to the row's position (index).
func keyLeader(key, index int, selected bool, s theme.Styles) string {
	if key < 0 {
		return leader(index, selected, s)
	}
	num := "  "
	if key > 0 {
		num = fmt.Sprintf("%d ", key)
	}
	if selected {
		return s.Accent.Render("▌") + s.Accent.Render(num)
	}
	return " " + s.Muted.Render(num)
}

// --- hub (module rows, area rows, recent command rows, and section dividers) ---

// hubItem renders one HubEntry row. Name/Short are program-authored (cobra
// names and Short strings compiled into this binary — the "recent" rows are
// command paths resolved against the registered tree, never shell-history
// text), so no termsafe boundary is needed here.
type hubItem struct{ entry HubEntry }

// FilterValue is empty for a section divider, so a filter never matches one.
func (i hubItem) FilterValue() string {
	if i.entry.Heading {
		return ""
	}
	return i.entry.Name
}

// label is the row's name as drawn: an area row ends in "›", the sign that
// enter opens a list rather than running something.
func (i hubItem) label() string {
	if i.entry.Members != nil {
		return i.entry.Name + " ›"
	}
	return i.entry.Name
}

func (i hubItem) render(index int, selected bool, width, col int, s theme.Styles) string {
	if i.entry.Heading {
		heading := "── " + i.entry.Name + " ──"
		if width > 0 {
			heading = fitWords(heading, width-leaderWidth)
		}
		return "   " + s.Muted.Render(heading)
	}
	return renderHubRow(keyLeader(i.entry.Key, index, selected, s), i.label(), i.entry.Short, selected, width, col, s)
}

// renderHubRow draws a hub or leaf row: leader, name column, description. The
// selected row keeps its description, so the row under the cursor is never
// the one row that says nothing.
func renderHubRow(lead, name, desc string, selected bool, width, col int, s theme.Styles) string {
	nameCell, descCell, _ := hubRow(name, desc, leaderWidth, col, width)
	if selected {
		nameCell = s.Selected.Render(nameCell)
	} else {
		nameCell = s.Fg.Render(nameCell)
	}
	if descCell == "" {
		return lead + nameCell
	}
	return lead + nameCell + "  " + s.Muted.Render(descCell)
}

// --- hub leaf (one runnable verb inside a module's drill-down list) ---

type leafItem struct{ leaf HubLeaf }

func (i leafItem) FilterValue() string { return i.leaf.Name }

// desc is the row's description: its Short, like every other hub row. The
// usage a leaf needing an argument still has to be given ("pr <ref>") shows
// on the "$ forgectl …" line under the list; a leaf with no Short falls back
// to its Use line.
func (i leafItem) desc() string {
	if i.leaf.Short == "" {
		return i.leaf.Use
	}
	return i.leaf.Short
}

func (i leafItem) render(index int, selected bool, width, col int, s theme.Styles) string {
	return renderHubRow(leader(index, selected, s), i.leaf.Name, i.desc(), selected, width, col, s)
}
