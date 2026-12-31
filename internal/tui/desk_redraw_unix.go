//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"reflect"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/cameronsjo/forgectl/internal/desk"
)

// deskDrawn holds the frame View last drew, so messages that change nothing
// on screen do not lay it out again: on an idle desk that was most of the CPU
// time, and it grew with the history (#1803). Update gives the model a new
// one when the frame may differ; an older copy of the model keeps its own.
type deskDrawn struct {
	view tea.View
	at   time.Time // when view was drawn; zero until then
}

// Update handles msg, then decides whether the drawn frame still stands.
func (m deskModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	n, ok := next.(deskModel)
	if !ok {
		return next, cmd
	}
	if n.drawn == nil || n.redrawAfter(msg, m) {
		n.drawn = &deskDrawn{}
	}
	return n, cmd
}

// View is the frame for the model as it is now, drawn once per deskDrawn.
func (m deskModel) View() tea.View {
	if m.drawn == nil {
		return m.draw()
	}
	if m.drawn.at.IsZero() {
		m.drawn.at = m.now()
		m.drawn.view = m.draw()
	}
	return m.drawn.view
}

// redrawAfter reports whether msg may have changed the frame since old. Only
// a tick and a scan can leave it standing; anything else redraws.
func (m deskModel) redrawAfter(msg tea.Msg, old deskModel) bool {
	if m.rv != nil {
		return true // the run view counts and loads on its own
	}
	switch msg.(type) {
	case deskTickMsg:
		return m.frameAged()
	case deskScanMsg:
		return m.scanShows(old)
	}
	return true
}

// frameAged reports whether time alone has changed the drawn frame enough to
// redraw it. A running item's clock steps every second. Everything else is
// told in minutes or more, so it is redrawn when the header's clock steps: the
// clock is never late, and an age or the uptime is by less than a minute.
func (m deskModel) frameAged() bool {
	if m.drawn.at.IsZero() {
		return false // not drawn yet: View draws it as of then
	}
	if slices.ContainsFunc(m.rows, func(r queueRow) bool { return r.kind == rowRunning }) {
		return true
	}
	// Truncate drops the monotonic reading, which can stop while the machine
	// sleeps: the minutes compared are the wall clock's.
	return !m.now().Truncate(time.Minute).Equal(m.drawn.at.Truncate(time.Minute))
}

// scanShows reports whether a scan changed anything the frame is drawn from.
// When the queue was read (Snapshot.Taken) is not on the frame.
func (m deskModel) scanShows(old deskModel) bool {
	if m.message != old.message || m.cursor != old.cursor {
		return true
	}
	if m.snap == nil || old.snap == nil {
		return m.snap != old.snap
	}
	sameRow := func(x, y queueRow) bool { return x.kind == y.kind && x.item.Name == y.item.Name }
	return m.snap.Dir != old.snap.Dir ||
		!slices.EqualFunc(m.rows, old.rows, sameRow) ||
		!sameItems(m.snap.Pending, old.snap.Pending) ||
		!sameItems(m.snap.Running, old.snap.Running) ||
		!sameItems(m.snap.Done, old.snap.Done) ||
		!sameItems(m.snap.Skipped, old.snap.Skipped) ||
		m.frame.AsksNote != old.frame.AsksNote ||
		!reflect.DeepEqual(m.frame.Asks, old.frame.Asks) ||
		!reflect.DeepEqual(m.frame.Steps, old.frame.Steps) ||
		!reflect.DeepEqual(m.frame.Records, old.frame.Records) ||
		!reflect.DeepEqual(m.frame.FailTails, old.frame.FailTails)
}

// sameItems compares item by item: one DeepEqual over a long history also
// tracks every pointer in it, and costs about a third more.
func sameItems(a, b []desk.Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(&a[i], &b[i]) {
			return false
		}
	}
	return true
}
