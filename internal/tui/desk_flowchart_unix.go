// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package tui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/runview"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// The flowchart layout (desk show --live --layout flow) draws a run's steps
// top to bottom as boxes between a start and an end terminal: each box
// toned by its state, with its duration and its note beside it, the running
// one marked now, and the end showing how the run finished. The event
// timeline sits beside the chart when the window is wide enough, else below.

const (
	// flowBoxMin and flowBoxMax bound a step box's inner width; a longer id
	// is cut.
	flowBoxMin = 12
	flowBoxMax = 28
	// flowSideBySide is the narrowest window that puts the timeline beside
	// the chart rather than under it.
	flowSideBySide = 100
	// flowChartMax is the widest the chart column gets beside the timeline.
	flowChartMax = 64
)

// flowchartBody is the run view's body in the flowchart layout: rows lines
// at width.
func (v *deskRunView) flowchartBody(st theme.Styles, g runview.Glyphs, s runview.RunState, width, rows int) []string {
	var now time.Time
	if v.follow {
		now = time.Now()
		if v.clock != nil {
			now = v.clock()
		}
	}
	finished := runEnded(v.sourceLive())
	live, exit := v.live(s), s.Exit
	if finished && v.folder != nil {
		live, exit = v.sourceLive(), v.folder.At(v.folder.Len()).Exit
	}
	chart, focus := flowchart(st, g, s, v.timing(), runview.RunMark(g, live, exit), now, finished)

	rule := "events"
	if c := v.counts(s); c != "" {
		rule += " · " + c
	}
	if v.err != nil {
		rule += " · " + safeMessage(v.err.Error())
	}
	above := []string{st.Muted.Render(" " + rule)}
	counters := func(w int) {
		lines := wrapParts(v.counterParts(now), w-1)
		// In a short window the events matter more.
		for _, l := range lines[:min(len(lines), max(rows-6, 0)/3)] {
			above = append(above, st.Fg.Render(" "+l))
		}
	}

	if width >= flowSideBySide {
		chartW := min(flowChartMax, width*3/5)
		eventsW := width - chartW - 3
		counters(eventsW)
		left := flowWindow(chart, focus, rows)
		var right []string
		for _, l := range above {
			right = append(right, cut(l, eventsW))
		}
		right = append(right, v.flowEvents(st, eventsW, max(rows-len(above), 1))...)
		out := make([]string, rows)
		for i := range out {
			l, r := "", ""
			if i < len(left) {
				l = cut(left[i], chartW)
			}
			if i < len(right) {
				r = right[i]
			}
			out[i] = padTo(l, chartW) + st.Dim.Render(" │ ") + r
		}
		return out
	}
	counters(width)
	// The timeline below takes what it needs, up to a third of the rows (at
	// least two); the chart gets the rest, and the timeline any it leaves.
	events := 1
	if v.folder != nil {
		events = max(v.folder.Len(), 1)
	}
	chartRows := max(rows-min(events, max(rows/3, 2))-len(above), 1)
	out := flowWindow(chart, focus, chartRows)
	for i := range out {
		out[i] = cut(out[i], width)
	}
	for _, l := range above {
		out = append(out, cut(l, width))
	}
	return append(out, v.flowEvents(st, width, max(rows-len(out), 1))...)
}

// flowEvents is the timeline at width in rows lines.
func (v *deskRunView) flowEvents(st theme.Styles, width, rows int) []string {
	if v.folder == nil || v.folder.Len() == 0 {
		return []string{st.Muted.Render(" " + noEventsText(v.delta.Live))}
	}
	return runEvents(st, v.folder, v.at, width, rows, v.eventText)
}

// counterParts is the lens's counters over the events shown, one string each,
// without those the log never carries. now, when set, is when
// a running run's rates are measured to.
func (v *deskRunView) counterParts(now time.Time) []string {
	if v.folder == nil || len(v.delta.Counters) == 0 {
		return nil
	}
	if runEnded(v.sourceLive()) || v.sourceLive() == runview.LiveUnknown {
		now = time.Time{} // over, or an old log: the last event ends the count
	}
	var parts []string
	for _, t := range runview.CountTotals(v.delta.Counters, v.folder.Events()[:v.at], now) {
		if t.Events == 0 {
			continue
		}
		p := t.Label + " " + strconv.FormatInt(t.Total, 10)
		if t.Rate && t.PerMinute > 0 {
			p += " (" + rateText(t.PerMinute) + "/min)"
		}
		parts = append(parts, p)
	}
	return parts
}

// rateText is a rate with one decimal under ten, and never a zero for one
// that is not.
func rateText(r float64) string {
	switch {
	case r < 0.1:
		return "<0.1"
	case r < 10:
		return strconv.FormatFloat(r, 'f', 1, 64)
	}
	return strconv.FormatFloat(r, 'f', 0, 64)
}

// wrapParts joins parts with " · " over as many lines of w cells as they need.
// A part wider than w gets a line of its own.
func wrapParts(parts []string, w int) []string {
	var lines []string
	for _, p := range parts {
		if n := len(lines); n > 0 && ansi.StringWidth(lines[n-1])+3+ansi.StringWidth(p) <= w {
			lines[n-1] += " · " + p
			continue
		}
		lines = append(lines, p)
	}
	return lines
}

// flowWindow is rows lines of chart that keep line focus in view, a third
// of the way down when the chart is taller than rows.
func flowWindow(chart []string, focus, rows int) []string {
	if len(chart) <= rows {
		return slices.Clone(chart)
	}
	start := min(max(focus-rows/3, 0), len(chart)-rows)
	return slices.Clone(chart[start : start+rows])
}

// flowchart draws s top to bottom: a start terminal, a box per step in
// depth order, a diamond after a step whose check can send the run back, and
// an end terminal marked end. focus is the line to keep in
// view: the running step, else the end once the run is finished, else the
// last step that did anything. now, when set, counts a running step's time
// so far.
func flowchart(st theme.Styles, g runview.Glyphs, s runview.RunState, timing []runview.StepTiming, end runview.Mark, now time.Time, finished bool) (lines []string, focus int) {
	inner := flowBoxMin
	for _, x := range s.Steps {
		inner = max(inner, ansi.StringWidth(x.Title())+2)
	}
	inner = min(inner, flowBoxMax)
	dim := st.Dim
	arrow := func() {
		lines = append(lines, "  "+dim.Render(center("↓", inner+2)))
	}
	terminal := func(label, side string, below bool) {
		bottom := "╰" + strings.Repeat("─", inner) + "╯"
		if below {
			bottom = "╰" + center("┬", inner, '─') + "╯"
		}
		lines = append(lines,
			"  "+dim.Render("╭"+strings.Repeat("─", inner)+"╮"),
			"  "+dim.Render("│")+st.Fg.Render(center(label, inner))+dim.Render("│")+side,
			"  "+dim.Render(bottom))
	}

	terminal("Start", "", true)
	arrow()
	if len(s.Steps) == 0 {
		lines = append(lines, "  "+st.Muted.Render(center("no step model", inner+2)))
		arrow()
	}

	titles := map[string]string{}
	for _, x := range s.Steps {
		titles[x.ID] = x.Title()
	}
	after := map[string][]string{}
	for _, e := range s.Edges {
		after[e[1]] = append(after[e[1]], e[0])
	}
	depth := stepDepths(s)
	order := make([]int, len(s.Steps))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return depth[a] - depth[b] })

	focus, lastActive := -1, 0
	for k, i := range order {
		x := s.Steps[i]
		mk := runview.StepMark(g, x.Status, runview.RunnerState(timing, x.ID))
		tone := runToneStyle(st, mk.Tone)
		state := mk.Glyph + " " + mk.Word
		d := runview.StepDur(timing, x)
		if d == 0 && x.Status == runview.StepRunning && !x.Start.IsZero() && !now.IsZero() {
			d = now.Sub(x.Start)
		}
		if d > 0 {
			state += " " + d.Round(time.Second).String()
		}
		side := "  " + tone.Render(state)
		if x.Status == runview.StepRunning {
			side += st.Accent.Render(" ← now")
			if focus < 0 {
				focus = len(lines) + 1
			}
		}
		if x.Tries > 1 {
			side += tone.Render(" · try " + strconv.Itoa(x.Tries))
		}
		if x.Status != runview.StepPending {
			lastActive = len(lines) + 1
		}
		var note []string
		if x.Note != "" {
			note = append(note, x.Note)
		}
		if p := after[x.ID]; len(p) > 0 && (k == 0 || len(p) > 1 || p[0] != s.Steps[order[k-1]].ID) {
			names := make([]string, len(p))
			for j, id := range p {
				names[j] = cmp.Or(titles[id], id)
			}
			note = append(note, "after "+strings.Join(names, ", "))
		}
		bottomSide := ""
		if len(note) > 0 {
			bottomSide = "  " + st.Muted.Render(strings.Join(note, " · "))
		}
		lines = append(lines,
			"  "+tone.Render("┌"+strings.Repeat("─", inner)+"┐"),
			"  "+tone.Render("│")+tone.Render(center(cutPlain(x.Title(), inner-2), inner))+tone.Render("│")+side,
			"  "+tone.Render("└"+center("┬", inner, '─')+"┘")+bottomSide)
		if x.Retry > 0 {
			lines = append(lines, flowCheck(st, x, inner)...)
		}
		arrow()
	}
	endSide := "  " + runToneStyle(st, end.Tone).Render(end.Glyph+" "+end.Word)
	endAt := len(lines) + 2
	terminal("End", endSide, false)
	switch {
	case focus >= 0:
	case finished:
		focus = endAt
	default:
		focus = lastActive
	}
	return lines, focus
}

// flowCheckMax bounds a check's question; a longer one is cut.
const flowCheckMax = 16

// flowCheck is the decision under step x's box: the question, its "no" branch
// looping back to the step with the retries used so far, and its "yes" branch
// going on.
func flowCheck(st theme.Styles, x runview.StepState, inner int) []string {
	pad := strings.Repeat(" ", 2+(inner+1)/2) // the column the arrows are in
	used := max(x.Tries-1, 0)
	retries, tone := "up to "+plural(x.Retry, "retry", "retries"), st.Muted
	switch {
	case used > x.Retry:
		retries, tone = "retry "+strconv.Itoa(used)+", limit "+strconv.Itoa(x.Retry), st.Danger
	case used > 0:
		retries, tone = "retry "+strconv.Itoa(used)+" of "+strconv.Itoa(x.Retry), st.Warn
	}
	if used >= x.Retry && x.Status == runview.StepFailed {
		tone = st.Danger
	}
	ask := "◆ " + cutPlain(x.Check, flowCheckMax) + " ─ no ─"
	yes := "│ yes"
	loop := strings.Repeat(" ", ansi.StringWidth(ask)-ansi.StringWidth(yes)-3) + "◀──╯"
	return []string{
		pad + st.Fg.Render(ask) + tone.Render("╮ "+retries),
		pad + st.Dim.Render(yes) + tone.Render(loop),
	}
}

// center is s centered in w cells, padded with fill (a space when none is
// given). s must be plain text no wider than w.
func center(s string, w int, fill ...rune) string {
	f := " "
	if len(fill) > 0 {
		f = string(fill[0])
	}
	gap := max(w-ansi.StringWidth(s), 0)
	return strings.Repeat(f, gap/2) + s + strings.Repeat(f, gap-gap/2)
}

// cutPlain cuts plain text to w cells with an ellipsis.
func cutPlain(s string, w int) string { return ansi.Truncate(s, w, "…") }
