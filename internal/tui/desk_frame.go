package tui

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// The desk dashboard (`forgectl desk`): one frame of it, drawn from a desk
// snapshot and nothing else. Everything in this file is pure, so a frame is
// the same bytes for the same inputs: the goldens and `desk --frame` rely on
// that. The interactive model (desk_model_unix.go) owns the I/O and calls in.
//
// Every value that came from a script or the desk directory (a name, WHAT,
// WHY, a script line, a step id or command, a refusal reason) goes through
// deskText, which is termsafe.SafeLine, before it is laid out.

// DeskFrameOptions is what a frame needs beyond the snapshot.
type DeskFrameOptions struct {
	// Dir is the desk directory as the header shows it, with the home prefix
	// already turned into "~" (see TildePath).
	Dir string
	// Started is when the desk came up, for "up 4h37m"; zero leaves it out.
	Started time.Time
	// Theme is the palette; nil means theme.Default().
	Theme *theme.Theme
	// ASCII draws the desk's marks, borders and bars in ASCII (--no-icons).
	ASCII bool
	// Steps holds a running or finished batch's status.tsv rows, by item
	// name. A batch with none draws as all waiting.
	Steps map[string][]desk.StepStatus
	// Records holds the bytes of items that are no longer pending (a running
	// item's record), by name, for the focus panel. Pending items carry their
	// own bytes in the snapshot.
	Records map[string][]byte
	// FailTails holds the last lines of a failed run's log, by item name,
	// already sanitized as the log view sanitizes them (LoadDeskFailures).
	// The focus panel shows them above the log hint (#1484).
	FailTails map[string][]string
	// Newer is the version of a forgectl installed on PATH that is newer
	// than the one drawing the frame. When set, a line under the header says
	// so and how to restart (#1180); "" draws no such line.
	Newer string
	// Asks are the open asks, most urgent first: a queue row each (#1481).
	Asks []ask.Item
	// AsksNote says what is wrong with the asks log, already inert, on a line
	// under the header; "" draws no such line.
	AsksNote string
}

// RenderDeskFrame draws one frame of the desk at width x height as of now,
// with the first queue row selected. height <= 0 means "as tall as it needs".
func RenderDeskFrame(snap *desk.Snapshot, width, height int, now time.Time, opts DeskFrameOptions) string {
	return deskFrame{snap: snap, width: width, height: height, now: now, opts: opts}.render()
}

// Layout constants.
const (
	// deskWideMin is the narrowest window that gets the three stat tiles;
	// below it they collapse to one summary line and the bars shrink.
	deskWideMin = 72
	// deskShortHash is how many hex characters of an item's sha256 the focus
	// panel shows, the same short form `desk status` prints. Display only:
	// hashes are always compared in full.
	deskShortHash = 12
	// deskSparkHours is how many hourly buckets a tile's sparkline covers.
	deskSparkHours = 24
	// deskTileRows is a tile's height: its border plus three lines.
	deskTileRows = 5
	// deskRecentDone is how long a finished run stays in the queue panel, and
	// deskRecentMax how many of them may.
	deskRecentDone = 30 * time.Minute
	deskRecentMax  = 3
	// deskChangedFor is how long an item skipped as changed stays in the queue.
	deskChangedFor = 24 * time.Hour
	// deskFocusBody is how many script lines or steps the focus panel shows
	// when the window has room, and deskFocusBodyMin when it is short.
	deskFocusBody    = 3
	deskFocusBodyMin = 1
	// deskFocusBodyMax is the most it shows when the timeline leaves room.
	deskFocusBodyMax = 8
	// deskHistoryDefault caps history and timeline rows when the height is
	// unknown, and what the focus panel leaves them before it grows.
	deskHistoryDefault = 10
	// deskTextMax caps any one untrusted value, in rendered runes, before the
	// panel cuts it to the width.
	deskTextMax = 512
	// deskNameMax caps the name column, so a wide window does not push a
	// row's bar and detail far from its name.
	deskNameMax = 36
)

// deskPad is the blank columns between a panel's side border and its text:
// two in a wide window, one where every column counts.
func deskPad(width int) int {
	if width >= deskWideMin {
		return 2
	}
	return 1
}

// deskTextW is the width of a panel's text area in a frame width cells wide.
func deskTextW(width int) int { return width - 2 - 2*deskPad(width) }

// deskPanel is Panel with the frame's padding. frameWidth picks the padding
// and w is this panel's own width; they differ only for the stat tiles.
func deskPanel(st theme.Styles, frameWidth, w int, title, strip string, lines []string) string {
	return PanelPadded(st, w, deskPad(frameWidth), title, strip, lines)
}

// deskText renders untrusted text as one inert line. Tabs become spaces
// first, so a script's indentation reads as indentation rather than "\t".
func deskText(s string) string {
	return termsafe.SafeLineMax(strings.ReplaceAll(s, "\t", "    "), deskTextMax)
}

// TildePath shows dir with a leading home directory as "~".
func TildePath(dir, home string) string {
	if home != "" && home != "/" {
		if dir == home {
			return "~"
		}
		if rest, ok := strings.CutPrefix(dir, strings.TrimSuffix(home, "/")+"/"); ok {
			return "~/" + rest
		}
	}
	return dir
}

// rowKind is what a queue row is.
type rowKind int

const (
	rowWaiting rowKind = iota
	rowRefused
	rowRunning
	rowLost
	rowDone
	rowFailed
	rowChanged
	// rowSkipped is an item skipped for any reason but a change. Only the
	// timeline shows one; the queue panel never does.
	rowSkipped
	// rowHeld is a pending item that cannot run yet (desk.StateHeld): it
	// waits on an earlier item, or on a run of the same name. It becomes
	// waiting on its own.
	rowHeld
	// rowAsk is an open ask (queueRow.ask): answered with d, r, l and s, and
	// never run.
	rowAsk
)

// pendingRowKind is the row kind of a pending item.
func pendingRowKind(it desk.Item) rowKind {
	switch it.State {
	case desk.StateRefused:
		return rowRefused
	case desk.StateHeld:
		return rowHeld
	}
	return rowWaiting
}

// queueRow is one row of the queue panel.
type queueRow struct {
	kind rowKind
	item desk.Item
	// ask is the ask on a rowAsk row, and nil on every other.
	ask *ask.Item
}

// runnable reports whether `y` can run the row.
func (r queueRow) runnable() bool { return r.kind == rowWaiting }

// deskRows builds the queue panel's rows from a snapshot: waiting items,
// then running ones, then runs that ended in the last deskRecentDone, then
// items skipped because they changed in the last deskChangedFor.
func deskRows(snap *desk.Snapshot, now time.Time) []queueRow {
	if snap == nil {
		return nil
	}
	var rows []queueRow
	for _, it := range snap.Pending {
		rows = append(rows, queueRow{kind: pendingRowKind(it), item: it})
	}
	for _, it := range snap.Running {
		k := rowRunning
		if it.State == desk.StateLost {
			k = rowLost
		}
		rows = append(rows, queueRow{kind: k, item: it})
	}
	recent := 0
	for _, it := range snap.Done { // most recent first
		if recent == deskRecentMax || it.Ended.IsZero() || now.Sub(it.Ended) > deskRecentDone {
			break
		}
		rows = append(rows, queueRow{kind: doneKind(it), item: it})
		recent++
	}
	changed := 0
	for _, it := range snap.Skipped {
		if it.Meta.SkipReason != desk.SkipChanged || it.Meta.AddedAt == nil || now.Sub(*it.Meta.AddedAt) > deskChangedFor {
			continue
		}
		if changed == deskRecentMax {
			break
		}
		rows = append(rows, queueRow{kind: rowChanged, item: it})
		changed++
	}
	return rows
}

func doneKind(it desk.Item) rowKind {
	if it.ExitCode != nil && *it.ExitCode != 0 {
		return rowFailed
	}
	return rowDone
}

// deskFrame is one frame's inputs plus the model's view state.
type deskFrame struct {
	snap          *desk.Snapshot
	width, height int
	now           time.Time
	opts          DeskFrameOptions

	cursor int
	// footer replaces the key hints when set: a prompt or the last result.
	// It is already safe and styled.
	footer string
	// confirming marks a y/n prompt in the footer: a dashboard it crowds out
	// says so, rather than that the window is too small to run items, since
	// the prompt itself is how they run.
	confirming bool
	// canUndo marks a skip this desk can undo, so the footer offers u only
	// then (#1108).
	canUndo bool
	// tlNew is how many timeline entries are new since the operator last
	// closed the timeline; the footer's t hint carries it.
	tlNew int
	// history puts the finished-runs panel (h) where the timeline panel sits
	// by default.
	history bool
	// roomy is set by layout for a frame with room to spare: the header
	// splits, panels stack with a blank line between and the timeline spaces
	// its entries. It is never an input.
	roomy bool
	// tight is set by layout when the window has no row to spare for the
	// sha256's own row: the hash shares the name's row instead, so a short
	// window still shows all it did and y works wherever it did (#1490). It is
	// never an input.
	tight bool
}

// rows is the queue as this frame draws it.
func (f deskFrame) rows() []queueRow { return deskQueue(f.snap, f.opts.Asks, f.now) }

func (f deskFrame) styles() (theme.Styles, theme.Theme) {
	th := theme.Default()
	if f.opts.Theme != nil {
		th = *f.opts.Theme
	}
	return th.Styles(), th
}

// render lays the frame out: header, tiles (or a summary line), queue,
// focus, the timeline (or the history, behind h), footer. With a known height
// the frame is exactly that many lines; the timeline takes what the others
// leave.
func (f deskFrame) render() string {
	lines, _ := f.layout()
	return asciiFrame(strings.Join(lines, "\n"), f.opts.ASCII)
}

// deskMinWidth is the narrowest window the frame is drawn for; a narrower
// terminal cuts the right of every line.
const deskMinWidth = 40

// focusShown reports whether this frame, as drawn, shows the selected row's
// short sha256, what and why in full. y runs an item only when it does: the
// operator approves by matching that hash, so a frame too small to show it
// must not let y act (#1098).
func (f deskFrame) focusShown() bool {
	_, shown := f.layout()
	return shown
}

// focusShownFor is focusShown for the item named name: the frame's selected
// row must be that item, so the gate and the run cannot drift apart.
func (f deskFrame) focusShownFor(name string) bool {
	rows := f.rows()
	c := min(max(f.cursor, 0), max(len(rows)-1, 0))
	return len(rows) > 0 && rows[c].item.Name == name && f.focusShown()
}

// layout builds the frame's lines and reports whether the selected row's
// focus head (with its short sha256), what and why are all on screen.
//
// The focus panel is what the operator approves from, so it is placed
// before everything but the header, the footer and one queue row: a short
// window gives up the tiles, then the summary line, then the script preview
// and the timeline (down to one line), then queue rows. Below that minimum
// the frame says it is too small instead of drawing a focus panel with its hash cut off.
func (f deskFrame) layout() ([]string, bool) {
	if f.opts.AsksNote != "" {
		// The note is about asks and can stay for good, so it never costs a
		// waiting script the rows y needs: without them it is left out.
		bare := f
		bare.opts.AsksNote = ""
		if lines, shown := bare.layout(); shown {
			if _, still := f.layoutNoted(); !still {
				return lines, true
			}
		}
	}
	return f.layoutNoted()
}

// layoutNoted is layout with every notice drawn.
func (f deskFrame) layoutNoted() ([]string, bool) {
	st, _ := f.styles()
	width := max(f.width, deskMinWidth)
	rows := f.rows()
	cursor := min(max(f.cursor, 0), max(len(rows)-1, 0))

	// A narrow window draws only the header, the too-small line and the
	// footer, each at the width it really has, so none of them is cut by the
	// terminal instead (#1152).
	headW := width
	if f.narrow() {
		headW = f.width
	}
	header := f.header(st, headW)
	notice := f.notice(st, headW)
	footer := f.footerLines(st, width)
	focusMin := f.focusPanel(st, width, rows, cursor, 0)
	if f.height <= 0 {
		// No height to spend: the frame is as tall as it needs, so it breathes.
		f.roomy = true
		head := append(f.headerRoomy(st, width), notice...)
		top := []string{cut(f.summary(st), width)}
		if width >= deskWideMin {
			top = f.tiles(st, width)
		}
		queue := f.queuePanel(st, width, rows, cursor, max(len(rows), 1))
		focus := f.focusPanel(st, width, rows, cursor, deskFocusBody)
		lines := slices.Concat(stack(head, top, queue, focus, f.lowerPanel(st, width, -1)), footer)
		focusAt := len(stack(head, top, queue)) + 1
		return lines, f.essentialShown(lines, focusAt, focusMin, rows, cursor)
	}

	avail := f.height - 1 - len(notice) - len(footer)
	if avail < deskQueueMin+len(focusMin) {
		f.tight = true
		focusMin = f.focusPanel(st, width, rows, cursor, 0)
	}
	need := deskQueueMin + len(focusMin)
	var top []string
	haveTiles := false
	switch {
	case width >= deskWideMin && avail-deskTileRows >= need:
		top = f.tiles(st, width)
		haveTiles = true
	case avail-1 >= need:
		top = []string{cut(f.summary(st), width)}
	}
	if avail-len(top) < need || f.narrow() {
		return f.tooSmall(st, append([]string{header}, notice...), footer, rows, cursor), false
	}
	avail -= len(top)

	queueMax := avail / 3
	if !f.history && !f.timelineAdds() {
		// The timeline is one line, so the queue may have the room it leaves.
		queueMax = max(queueMax, avail-2-len(f.focusPanel(st, width, rows, cursor, deskFocusBody))-1)
	}
	queueLines := min(max(len(rows), 1), max(deskQueueMin, queueMax), avail-2-len(focusMin))
	queue := f.queuePanel(st, width, rows, cursor, queueLines)
	if !f.tight && len(queue)+len(f.focusPanel(st, width, rows, cursor, deskFocusBodyMin)) >= avail {
		// Nothing to spare: the hash's own row would cost the timeline its line.
		f.tight = true
		focusMin = f.focusPanel(st, width, rows, cursor, 0)
	}

	// A tall pane breathes: the header splits in two, a blank line sits
	// between stacked panels and the timeline spaces its entries. The extra
	// lines are paid out of the timeline's room, and only when it still keeps
	// what it wants, so a short pane keeps today's density.
	roomy := haveTiles && f.snap != nil && !f.history &&
		avail-len(queue)-len(f.focusPanel(st, width, rows, cursor, deskFocusBody))-deskRoomyExtra >= f.roomyLowerNeed(st, width)
	if roomy {
		f.roomy = true
		avail -= deskRoomyExtra
	}

	body := deskFocusBody
	if f.snap != nil {
		// Rows the timeline will not use go to the script preview.
		want := f.lowerWant(st, width)
		for b := deskFocusBodyMax; b > deskFocusBody; b-- {
			if len(queue)+len(f.focusPanel(st, width, rows, cursor, b))+want <= avail {
				body = b
				break
			}
		}
	}
	// Queue and focus keep their rows; the timeline takes what is left and
	// shrinks first, down to one summary line.
	focus := f.focusPanel(st, width, rows, cursor, body)
	if len(queue)+len(focus) >= avail { // leave the summary line a row
		focus = f.focusPanel(st, width, rows, cursor, deskFocusBodyMin)
	}
	if len(queue)+len(focus) > avail {
		focus = focusMin
	}
	lower := f.lowerPanel(st, width, max(avail-len(queue)-len(focus), 0))

	focusAt := 1 + len(notice) + len(top) + len(queue)
	sections := slices.Concat([]string{header}, notice, top, queue, focus, lower)
	if roomy {
		head := append(f.headerRoomy(st, width), notice...)
		sections = stack(head, top, queue, focus, lower)
		focusAt = len(stack(head, top, queue)) + 1
	}
	lines := fitHeight(sections, f.height-len(footer))
	lines = append(lines, footer...)
	return lines, f.essentialShown(lines, focusAt, focusMin, rows, cursor)
}

// deskRoomyExtra is what a roomy frame spends over a compact one: the
// header's stats line and a blank line between each of the four stacked
// sections. deskRoomyLowerMin is the most the timeline must still keep after
// that, in lines, for the frame to go roomy.
const (
	deskRoomyExtra    = 5
	deskRoomyLowerMin = 12
)

// roomyLowerNeed is the lines the panel under the focus must keep, once a
// roomy frame has paid for its blank lines, for the frame to go roomy: all of
// what it wants spaced out, up to deskRoomyLowerMin. The history panel (h)
// is a dense list and never goes roomy.
func (f deskFrame) roomyLowerNeed(st theme.Styles, width int) int {
	f.roomy = true
	return min(f.lowerWant(st, width), deskRoomyLowerMin)
}

// stack joins sections top to bottom with one blank line between each pair
// of non-empty ones.
func stack(sections ...[]string) []string {
	var out []string
	for _, s := range sections {
		if len(s) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, s...)
	}
	return out
}

// deskQueueMin is the queue panel's height with one row: its border and the
// row.
const deskQueueMin = 3

// narrow reports a known window narrower than the frame, which cuts the
// right of every line. 0 means the width is unknown, drawn at the minimum.
func (f deskFrame) narrow() bool { return f.width > 0 && f.width < deskMinWidth }

// fitHeight cuts lines to n, or pads them with blank lines to n.
func fitHeight(lines []string, n int) []string {
	n = max(n, 0)
	if len(lines) > n {
		return lines[:n]
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines
}

// essentialShown checks the drawn lines, not the plan: the smallest focus
// panel's top border, head, what and why (all of focusMin but its bottom
// border) must sit at start in lines exactly as drawn, inside the window,
// and the row under the name (the name's own row in a tight frame) must carry
// the item's short sha256.
func (f deskFrame) essentialShown(lines []string, start int, focusMin []string, rows []queueRow, cursor int) bool {
	if len(rows) == 0 || f.narrow() {
		return false
	}
	it := rows[cursor].item
	if !desk.ValidSHA256(it.Meta.SHA256) {
		return false
	}
	n := len(focusMin) - 1
	if start+n > len(lines) || (f.height > 0 && start+n > f.height) {
		return false
	}
	for i := range n {
		if lines[start+i] != focusMin[i] {
			return false
		}
	}
	hashRow := start + 2 // under the border and the name
	if f.tight {
		hashRow = start + 1
	}
	return strings.Contains(ansi.Strip(lines[hashRow]), "sha256 "+it.Meta.SHA256[:deskShortHash])
}

// tooSmall is the frame for a window that cannot show the focus panel: the
// header, a line saying which dimension is short, as much of the queue as
// fits, and the footer. A narrow window asks for the minimum width; past it,
// the rows asked for are measured at the current width, where what and why
// wrap as drawn. The key hints leave out y, and a whenever any item it
// would run fails the same test (CAM-1130).
//
// A window narrower than deskMinWidth gets no queue panel: its borders are
// drawn deskMinWidth wide, so the terminal would cut or wrap every row into
// a garbled dashboard under the line asking for more columns (#1152).
func (f deskFrame) tooSmall(st theme.Styles, head, footer []string, rows []queueRow, cursor int) []string {
	width := max(f.width, deskMinWidth)
	visible := width
	if f.narrow() {
		visible = f.width
	}
	var text string
	switch {
	case f.confirming:
		text = "dashboard hidden while you confirm"
	case f.narrow():
		text = fmt.Sprintf("too small: needs %d columns", deskMinWidth)
	default:
		need := len(head) + deskQueueMin + len(f.focusPanel(st, width, rows, cursor, 0)) + 1
		text = fmt.Sprintf("too small to show the sha256 · make the window %d rows tall to run items", need)
		if len(rows) > 0 && rows[cursor].kind == rowAsk {
			text = fmt.Sprintf("too small to show this ask · make the window %d rows tall", need)
		}
		if ansi.StringWidth(text) > visible {
			text = fmt.Sprintf("too small: make it %d rows tall", need)
		}
	}
	if f.footer == "" {
		footer = []string{cut(f.hints(st, visible, false), visible)}
	}
	lines := make([]string, 0, len(head)+1)
	for _, h := range head {
		lines = append(lines, cut(h, visible))
	}
	lines = append(lines, cut(st.Warn.Render(text), visible))
	if room := f.height - len(lines) - len(footer); room >= deskQueueMin && !f.narrow() {
		lines = append(lines, f.queuePanel(st, width, rows, cursor, room-2)...)
	}
	return append(fitHeight(lines, f.height-len(footer)), footer...)
}

// deskPromptRoom is how many lines a footer prompt may take in a window
// height lines tall: half of it, and at least two. 0 or less means the
// height is unknown and there is no limit. The model pages the a prompt to
// this, so the frame never has to cut a hash out of it.
func deskPromptRoom(height int) int {
	if height <= 0 {
		return 0
	}
	return max(height/2, 2)
}

// footerLines is the footer cut to the width: the key hints, or the prompt
// or result the model set. A prompt may span lines (a full hash per item);
// the model keeps it within deskPromptRoom. One that is longer anyway is cut
// to that room and says so; nothing is ever drawn over the dashboard.
func (f deskFrame) footerLines(st theme.Styles, width int) []string {
	if f.footer == "" {
		return []string{cut(f.hints(st, width, true), width)}
	}
	lines := strings.Split(f.footer, "\n")
	if room := deskPromptRoom(f.height); room > 0 && len(lines) > room {
		more := len(lines) - (room - 1)
		lines = append(lines[:room-1], st.Muted.Render(fmt.Sprintf("  … %d more lines not shown", more)))
	}
	for i, l := range lines {
		lines[i] = cut(l, width)
	}
	return lines
}

// waiting counts the items that can run; tty counts the TTY ones among them.
func (f deskFrame) waiting() (n, tty int, oldest time.Time) {
	if f.snap == nil {
		return 0, 0, time.Time{}
	}
	for _, it := range f.snap.Pending {
		if it.State != desk.StateWaiting {
			continue
		}
		n++
		if it.TTY {
			tty++
		}
		if it.Meta.AddedAt != nil && (oldest.IsZero() || it.Meta.AddedAt.Before(oldest)) {
			oldest = *it.Meta.AddedAt
		}
	}
	return n, tty, oldest
}

// headline is "desk ◌ 3 waiting": what the desk is doing, in words so it
// reads without colour (#1107), with the mark the queue rows give that state.
// It is the one place the dashboard counts what waits (#1490).
func (f deskFrame) headline(st theme.Styles) string {
	n, _, _ := f.waiting()
	state := st.Dim.Render("○ idle")
	asks := st.Accent.Render("◇ " + plural(len(f.opts.Asks), "ask", "asks"))
	switch running := f.runningCount(); {
	case n > 0:
		state = st.Accent.Render("◌ " + strconv.Itoa(n) + " waiting")
		if len(f.opts.Asks) > 0 {
			state += st.Muted.Render(" · ") + asks
		}
	case len(f.opts.Asks) > 0:
		state = asks
	case running > 0:
		// Nothing waits for the operator, but the desk is not idle.
		state = st.Active.Render("● " + strconv.Itoa(running) + " running")
	}
	return st.Header.Render("desk") + " " + state
}

func (f deskFrame) header(st theme.Styles, width int) string {
	left := f.headline(st)
	if f.opts.Dir != "" {
		left += st.Muted.Render(" · " + deskText(f.opts.Dir))
	}
	var right []string
	if !f.opts.Started.IsZero() {
		right = append(right, "up "+uptime(f.now.Sub(f.opts.Started)))
	}
	right = append(right, f.now.Format("15:04"))
	r := st.Muted.Render(strings.Join(right, " · "))
	left = cut(left, width-ansi.StringWidth(r)-2)
	return left + strings.Repeat(" ", max(width-ansi.StringWidth(left)-ansi.StringWidth(r), 1)) + r
}

// headerRoomy is the header for a frame with room: a title line (the desk,
// what it is doing, the clock) over a quieter line with the uptime and the
// directory, where the operator checks which desk this is.
func (f deskFrame) headerRoomy(st theme.Styles, width int) []string {
	left := f.headline(st)
	clockText := st.Muted.Render(f.now.Format("15:04"))
	title := left + strings.Repeat(" ", max(width-ansi.StringWidth(left)-ansi.StringWidth(clockText), 1)) + clockText
	var parts []string
	if !f.opts.Started.IsZero() {
		parts = append(parts, st.Dim.Render("up "+uptime(f.now.Sub(f.opts.Started))))
	}
	if f.opts.Dir != "" {
		parts = append(parts, st.Muted.Render(deskText(f.opts.Dir)))
	}
	return []string{cut(title, width), cut(strings.Join(parts, st.Dim.Render(" · ")), width)}
}

// notice is the lines under the header: that a newer forgectl is installed
// than the one running (#1180), and what is wrong with the asks log, each only
// when it is so. The running desk keeps its old code until it is restarted, so
// fixes in the new one look missing.
func (f deskFrame) notice(st theme.Styles, width int) []string {
	var out []string
	if f.opts.Newer != "" {
		text := "newer forgectl installed (" + deskText(f.opts.Newer) + ") · q then forgectl desk to restart"
		out = append(out, cut(" "+st.Warn.Render(text), width))
	}
	if f.opts.AsksNote != "" {
		out = append(out, cut(" "+st.Warn.Render(f.opts.AsksNote), width))
	}
	return out
}

// uptime is a compact duration: 12m, 4h37m, 3d4h.
func uptime(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("%dd%dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	}
}

// clock renders a run's length as m:ss or h:mm:ss.
func clock(d time.Duration) string {
	d = max(d, 0).Round(time.Second)
	h, m, s := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// shortDur is a median's length: 41s, 3m, 2h.
func shortDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Round(time.Second)/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	default:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
}

// agoLabel is "23m ago", or "-" when the time is unknown.
func agoLabel(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	a := ageLabel(now.Sub(t))
	if a == "" {
		a = "<1m"
	}
	return a + " ago"
}

// stats are the tiles' numbers.
type deskStats struct {
	waiting, tty int
	oldest       time.Time
	arrivals     []float64
	startedToday int
	median       time.Duration
	hasMedian    bool
	runs         []float64
	ok, failed   int
	noExit       int
	changed      int
	lost         int
	failures     []float64
}

// hourBucket returns which of the deskSparkHours hourly buckets ending at now
// t falls in, or -1 when it is outside them.
func hourBucket(now, t time.Time) int {
	if t.IsZero() || t.After(now) {
		return -1
	}
	ago := int(now.Sub(t) / time.Hour)
	if ago >= deskSparkHours {
		return -1
	}
	return deskSparkHours - 1 - ago
}

func (f deskFrame) stats() deskStats {
	s := deskStats{
		arrivals: make([]float64, deskSparkHours),
		runs:     make([]float64, deskSparkHours),
		failures: make([]float64, deskSparkHours),
	}
	s.waiting, s.tty, s.oldest = f.waiting()
	if f.snap == nil {
		return s
	}
	y, mo, d := f.now.Date()
	today := time.Date(y, mo, d, 0, 0, 0, 0, f.now.Location())
	var durations []time.Duration
	all := slices.Concat(f.snap.Pending, f.snap.Running, f.snap.Done, f.snap.Skipped)
	for _, it := range all {
		if it.Meta.AddedAt != nil {
			if b := hourBucket(f.now, *it.Meta.AddedAt); b >= 0 {
				s.arrivals[b]++
			}
		}
	}
	for _, it := range slices.Concat(f.snap.Running, f.snap.Done) {
		if b := hourBucket(f.now, it.Started); b >= 0 {
			s.runs[b]++
		}
		if !it.Started.IsZero() && !it.Started.Before(today) {
			s.startedToday++
			if it.State == desk.StateDone && !it.Ended.IsZero() {
				durations = append(durations, it.Ended.Sub(it.Started))
			}
		}
	}
	for _, it := range f.snap.Done {
		switch {
		case it.ExitCode == nil:
			s.noExit++
		case *it.ExitCode == 0:
			s.ok++
		default:
			s.failed++
			if b := hourBucket(f.now, it.Ended); b >= 0 {
				s.failures[b]++
			}
		}
	}
	for _, it := range f.snap.Skipped {
		if it.Meta.SkipReason == desk.SkipChanged {
			s.changed++
		}
	}
	for _, it := range f.snap.Running {
		if it.State == desk.StateLost {
			s.lost++
		}
	}
	if len(durations) > 0 {
		s.median, s.hasMedian = median(durations), true
	}
	return s
}

func median(ds []time.Duration) time.Duration {
	ds = slices.Clone(ds)
	slices.Sort(ds)
	n := len(ds)
	if n%2 == 1 {
		return ds[n/2]
	}
	return (ds[n/2-1] + ds[n/2]) / 2
}

func (f deskFrame) tiles(st theme.Styles, width int) []string {
	s := f.stats()
	tw := width / 3
	widths := [3]int{tw, tw, width - 2*tw}
	// The header counts what waits; this tile says how long it has waited.
	oldest, oldestLabel := "-", "nothing waiting"
	if len(f.opts.Asks) > 0 {
		oldestLabel = "no scripts waiting"
	}
	if s.waiting > 0 {
		oldestLabel = "oldest"
		if !s.oldest.IsZero() {
			oldest = strings.TrimSuffix(agoLabel(f.now, s.oldest), " ago")
		}
	}
	med := "median -"
	if s.hasMedian {
		med = "median " + shortDur(s.median)
	}
	outcome := st.OK.Render("✓") + " " + strconv.Itoa(s.ok) + "  " + st.Danger.Render("✗") + " " + strconv.Itoa(s.failed)
	if s.noExit > 0 {
		outcome += "  " + st.Muted.Render("?") + " " + strconv.Itoa(s.noExit)
	}
	changed := strconv.Itoa(s.changed) + " changed"
	if s.lost > 0 {
		changed += " · " + strconv.Itoa(s.lost) + " lost"
	}
	panels := [3]string{
		deskPanel(st, width, widths[0], "waiting", "", []string{
			st.Header.Render(oldest),
			st.Muted.Render(oldestLabel),
			st.Accent.Render(Sparkline(s.arrivals, min(widths[0]-2-2*deskPad(width), deskSparkHours))),
		}),
		deskPanel(st, width, widths[1], "started today", "", []string{
			st.Header.Render(strconv.Itoa(s.startedToday)),
			st.Muted.Render(med),
			st.Active.Render(Sparkline(s.runs, min(widths[1]-2-2*deskPad(width), deskSparkHours))),
		}),
		deskPanel(st, width, widths[2], "outcomes", "", []string{
			outcome,
			st.Muted.Render(changed),
			st.Danger.Render(Sparkline(s.failures, min(widths[2]-2-2*deskPad(width), deskSparkHours))),
		}),
	}
	split := [3][]string{}
	for i, p := range panels {
		split[i] = strings.Split(p, "\n")
	}
	out := make([]string, deskTileRows)
	for r := range out {
		out[r] = split[0][r] + split[1][r] + split[2][r]
	}
	return out
}

// summary is the narrow window's stand-in for the three tiles. The header
// above it already counts what waits.
func (f deskFrame) summary(st theme.Styles) string {
	s := f.stats()
	var parts []string
	if !s.oldest.IsZero() {
		parts = append(parts, "oldest "+strings.TrimSuffix(agoLabel(f.now, s.oldest), " ago"))
	}
	parts = append(parts, strconv.Itoa(s.startedToday)+" started today")
	if s.hasMedian {
		parts = append(parts, "median "+shortDur(s.median))
	}
	parts = append(parts, "✓ "+strconv.Itoa(s.ok)+" ✗ "+strconv.Itoa(s.failed))
	if s.changed > 0 {
		parts = append(parts, strconv.Itoa(s.changed)+" changed")
	}
	return st.Muted.Render(strings.Join(parts, " · "))
}

// rowLook is a row's glyph, label and style.
func rowLook(st theme.Styles, k rowKind) (glyph, label string, style func(...string) string) {
	switch k {
	case rowRefused:
		return "⊘", "refused", st.Danger.Render
	case rowHeld:
		return "◔", "held", st.Muted.Render
	case rowRunning:
		return "●", "running", st.Active.Render
	case rowLost:
		return "?", "lost", st.Warn.Render
	case rowDone:
		return "✓", "done", st.OK.Render
	case rowFailed:
		return "✗", "failed", st.Danger.Render
	case rowChanged:
		return "!", "changed", st.Warn.Render
	case rowSkipped:
		return "–", "skipped", st.Muted.Render
	case rowAsk:
		return "◇", "ask", st.Accent.Render
	default:
		return "◌", "waiting", st.Accent.Render
	}
}

// itemLabel is "17 merge-when-green-1201": the number, a space, the stem.
func itemLabel(name string) string {
	num, stem, ok := strings.Cut(name, "-")
	if !ok || num == "" || strings.Trim(num, "0123456789") != "" {
		// A legacy done/ name with no NN- number ("07b-cleanup",
		// "operator-grow") is shown whole.
		return deskText(name)
	}
	return deskText(num + " " + stem)
}

// queueLeadW is a queue row's fixed columns: the selection mark, the glyph
// and its space, the label and its space, and the terminal mark.
const queueLeadW = 2 + 2 + 9 + 3

// queueWidths returns the name, bar and detail widths of the queue's rows.
// The name column is as wide as the longest name, up to a bit under half of
// what the fixed columns leave, so a row that has not run keeps room for its
// WHAT (#1490).
func queueWidths(width int, rows []queueRow) (nameW, barW, detailW int) {
	barW, detailW = 16, 12
	if width < deskWideMin {
		barW, detailW = 8, 9
	}
	longest := 0
	for _, r := range rows {
		if r.kind == rowAsk {
			continue // drawn by askQueueLine, with no name column
		}
		longest = max(longest, ansi.StringWidth(itemLabel(r.item.Name)))
	}
	room := deskTextW(width) - queueLeadW
	limit := room * 9 / 20
	if slices.ContainsFunc(rows, func(r queueRow) bool { return r.kind == rowRunning || r.kind == rowDone || r.kind == rowFailed }) {
		// A bar row keeps its whole detail: a cut exit code misleads.
		limit = min(limit, room-barW-2-detailW)
	}
	limit = min(max(limit, 8), deskNameMax)
	return min(max(longest, 8), limit), barW, detailW
}

func (f deskFrame) queuePanel(st theme.Styles, width int, rows []queueRow, cursor, lines int) []string {
	n, tty, _ := f.waiting()
	// A lost run is not running: it is counted on its own (#1106).
	running, lost := 0, 0
	if f.snap != nil {
		for _, it := range f.snap.Running {
			if it.State == desk.StateLost {
				lost++
			} else {
				running++
			}
		}
	}
	// The strip counts only what the header does not (#1490).
	var counts []string
	if running > 0 && n+len(f.opts.Asks) > 0 {
		counts = append(counts, st.Active.Render("●")+" "+strconv.Itoa(running)+" running")
	}
	if lost > 0 {
		counts = append(counts, st.Warn.Render("?")+" "+strconv.Itoa(lost)+" lost")
	}
	if tty > 0 {
		counts = append(counts, st.Steel.Render("⌨")+" "+strconv.Itoa(tty)+" tty")
	}
	strip := strings.Join(counts, "  ")
	var content []string
	if len(rows) == 0 {
		// An empty queue says how it fills, not only that it is empty (#1107).
		content = []string{
			st.Muted.Render("nothing waiting"),
			st.Muted.Render("Claude queues scripts with forgectl desk add; they appear here"),
		}
	} else {
		// When rows are cut, the last line says how many, as the timeline's
		// does, so a held or lost item below the fold is not silently hidden
		// (#1487). The window still follows the cursor.
		slots := lines
		if len(rows) > lines && lines > 1 {
			slots = lines - 1
		}
		start := 0
		if cursor >= slots {
			start = cursor - slots + 1
		}
		end := min(len(rows), start+slots)
		for i := start; i < end; i++ {
			content = append(content, f.queueLine(st, width, rows, i, i == cursor))
		}
		if hidden := len(rows) - (end - start); hidden > 0 && slots < lines {
			content = append(content, st.Muted.Render(fmt.Sprintf("  … %d more · j/k to move", hidden)))
		}
	}
	return strings.Split(deskPanel(st, width, width, "queue", strip, content), "\n")
}

// queueLine draws rows[i]. A row that has run, or is running, ends in its bar
// and how it went. Any other has nothing to measure, so it ends in what it is
// for instead (#1490).
func (f deskFrame) queueLine(st theme.Styles, width int, rows []queueRow, i int, selected bool) string {
	r := rows[i]
	if r.ask != nil {
		return askQueueLine(st, width, r.ask.Ask, selected)
	}
	nameW, barW, detailW := queueWidths(width, rows)
	glyph, label, look := rowLook(st, r.kind)
	pick := "  "
	name := padTo(cut(itemLabel(r.item.Name), nameW), nameW)
	if selected {
		pick = st.Accent.Render("▸ ")
		name = st.Selected.Render(name)
	} else {
		name = st.Fg.Render(name)
	}
	ttyMark := "   "
	if r.item.TTY {
		ttyMark = " " + st.Steel.Render("⌨") + " "
	}
	lead := pick + look(glyph) + " " + look(padTo(label, 8)) + " " + name + ttyMark
	switch r.kind {
	case rowRunning, rowDone, rowFailed:
	default:
		if r.item.What == "" {
			break
		}
		what := st.Muted.Render(deskText(r.item.What))
		if r.item.Stale {
			what = st.Warn.Render("stale") + st.Muted.Render(" · ") + what
		}
		return lead + cut(what, max(deskTextW(width)-queueLeadW-nameW, 1))
	}
	bar, detail := f.rowBar(st, r, barW)
	return lead + bar + "  " + cut(detail, detailW)
}

// rowBar draws a row's bar and its detail text.
func (f deskFrame) rowBar(st theme.Styles, r queueRow, w int) (string, string) {
	it := r.item
	switch r.kind {
	case rowWaiting:
		detail := st.Accent.Render("needs you")
		switch {
		case it.Stale:
			detail = st.Warn.Render("stale")
		case it.TTY:
			detail = st.Steel.Render("tty")
		}
		return BarThin(st, w, 0), detail
	case rowRefused:
		return BarThin(st, w, 0), st.Danger.Render("refused")
	case rowHeld:
		return BarThin(st, w, 0), st.Muted.Render("held")
	case rowLost:
		return BarThin(st, w, 0), st.Warn.Render("lost")
	case rowChanged:
		return BarThin(st, w, 0), st.Warn.Render("changed")
	case rowDone, rowFailed:
		fill := st
		detail := st.Muted.Render(clock(it.Ended.Sub(it.Started)))
		fill.Active = st.OK
		if r.kind == rowFailed {
			fill.Active = st.Danger
			detail = st.Danger.Render("exit " + strconv.Itoa(*it.ExitCode))
		}
		if it.Started.IsZero() || it.Ended.IsZero() {
			detail = st.Muted.Render("-")
			if r.kind == rowFailed {
				detail = st.Danger.Render("exit " + strconv.Itoa(*it.ExitCode))
			}
		}
		return BarThin(fill, w, 1), detail
	}
	// running
	elapsed := time.Duration(0)
	if !it.Started.IsZero() {
		elapsed = f.now.Sub(it.Started)
	}
	if it.Kind == desk.KindBatch {
		steps := f.opts.Steps[it.Name]
		segs := make([]Seg, len(steps))
		finished := 0
		for i, s := range steps {
			segs[i] = stepSeg(s.State)
			if s.State != desk.StepPending && s.State != desk.StepRunning {
				finished++
			}
		}
		detail := "starting"
		if len(steps) > 0 {
			detail = fmt.Sprintf("%d/%d steps", finished, len(steps))
		}
		return BarSegments(st, w, segs), st.Active.Render(detail)
	}
	detail := st.Active.Render(clock(elapsed))
	if typical, ok := f.typical(it.Stem); ok && typical > 0 {
		return BarThin(st, w, float64(elapsed)/float64(typical)), detail
	}
	// No earlier run to compare with: the shimmer is activity, not progress,
	// and the detail says the length so far (#1107).
	if w >= 16 {
		detail = st.Active.Render(clock(elapsed) + " so far")
	}
	return BarShimmer(st, w, int(elapsed/time.Second)), detail
}

// typical is the median length of earlier finished runs with the same stem.
func (f deskFrame) typical(stem string) (time.Duration, bool) {
	if f.snap == nil {
		return 0, false
	}
	var ds []time.Duration
	for _, it := range f.snap.Done {
		if it.Stem == stem && !it.Started.IsZero() && !it.Ended.IsZero() {
			ds = append(ds, it.Ended.Sub(it.Started))
		}
	}
	if len(ds) == 0 {
		return 0, false
	}
	return median(ds), true
}

func stepSeg(state string) Seg {
	switch state {
	case desk.StepOK:
		return SegDone
	case desk.StepRunning:
		return SegRunning
	case desk.StepFailed, desk.StepCancelled:
		return SegFailed
	default:
		return SegWaiting
	}
}

func stepGlyph(st theme.Styles, state string) string {
	switch state {
	case desk.StepOK:
		return st.OK.Render("✓")
	case desk.StepRunning:
		return st.Active.Render("●")
	case desk.StepFailed, desk.StepCancelled:
		return st.Danger.Render("✗")
	case desk.StepSkipped:
		return st.Muted.Render("-")
	default:
		return st.Dim.Render("◌")
	}
}

// focusPanel draws the selected row: what it is, why, and what it runs.
// body is how many script lines or steps to show; 0 leaves the script
// section out entirely.
func (f deskFrame) focusPanel(st theme.Styles, width int, rows []queueRow, cursor, body int) []string {
	if len(rows) == 0 {
		return strings.Split(deskPanel(st, width, width, "focus", "", []string{st.Muted.Render("the selected item's sha256, what and why show here")}), "\n")
	}
	r := rows[cursor]
	if r.ask != nil {
		return strings.Split(deskPanel(st, width, width, "focus", "", f.askFocusLines(st, width, *r.ask, body)), "\n")
	}
	it := r.item
	label := itemLabel(it.Name)
	state := st.Muted.Render(" · " + f.focusState(r))
	var lines []string
	// A changed item names both of its hashes in its note instead: the head
	// would show only the one it was queued at (#1106).
	switch {
	case !desk.ValidSHA256(it.Meta.SHA256) || r.kind == rowChanged:
		lines = []string{st.Selected.Render(label) + state}
	case f.tight:
		// One row for both: a long name is cut first so the hash is never the
		// part the panel cuts off. The panel's own cut ends in a "…" cell, so
		// the hash must end one cell short of the edge.
		hash := st.Muted.Render(" · sha256 ") + st.Fg.Render(it.Meta.SHA256[:deskShortHash])
		label = cut(label, max(deskTextW(width)-1-ansi.StringWidth(hash), 8))
		lines = []string{st.Selected.Render(label) + hash + state}
	default:
		// The short hash the agent reports and `desk status` prints, on its
		// own row so neither it nor the state after it is cut for a long name.
		lines = []string{
			st.Selected.Render(label),
			st.Muted.Render("sha256 ") + st.Fg.Render(it.Meta.SHA256[:deskShortHash]) + state,
		}
	}
	// A lost or changed item says what happened and what to do next, wrapped
	// under the head so the next step is never the part cut off. The smallest
	// panel (body 0) leaves it out: it is not what y needs, and y, s and u
	// say the same in the footer.
	if note := stateNote(r); note != "" && body > 0 {
		for _, l := range strings.Split(ansi.Wrap(note, max(deskTextW(width), 10), ""), "\n") {
			lines = append(lines, st.Warn.Render(strings.TrimRight(l, " ")))
		}
	}
	// The panel's text area is the width less the border and its padding.
	what, why := wrapField(it.What, deskTextW(width)), wrapField(it.Why, deskTextW(width))
	what, why = capFields(what, why, f.fieldRoom(width), max(deskTextW(width)-deskFieldLabelW, 10))
	lines = append(lines, drawField(st, "what", st.Fg.Bold(true), what)...)
	lines = append(lines, drawField(st, "why", st.Meta, why)...)
	content := it.Content
	if content == nil {
		content = f.opts.Records[it.Name]
	}
	bar := st.Dim.Render("┆ ")
	switch {
	case body == 0:
		// The smallest panel: the head, what and why, which y needs on screen.
	case r.kind == rowFailed:
		lines = append(lines, f.failLines(st, width, it, body)...)
	case r.kind == rowDone:
		lines = append(lines, bar+st.Muted.Render("l to view the log"))
	case content == nil:
	case it.Kind == desk.KindBatch:
		lines = append(lines, f.batchLines(st, it.Name, content, body)...)
	default:
		shown, hidden := scriptLines(content, body)
		if body < deskScriptMin {
			// Little room is left after what and why: one line, not a
			// preview too short to read.
			total, noun := len(shown)+hidden, "lines"
			if total == 1 {
				noun = "line"
			}
			lines = append(lines, bar+st.Muted.Render(fmt.Sprintf("script: %d %s · v to view", total, noun)))
			break
		}
		if len(shown) > 0 {
			lines = append(lines, bar+st.Muted.Render("script · the first lines it runs"))
		}
		for _, l := range shown {
			lines = append(lines, bar+st.Fg.Render(deskText(l)))
		}
		if hidden > 0 {
			lines = append(lines, bar+st.Muted.Render(fmt.Sprintf("… %d more lines · v to view", hidden)))
		}
	}
	return strings.Split(deskPanel(st, width, width, "focus", "", lines), "\n")
}

// deskScriptMin is the fewest script rows worth a preview; with fewer left
// after what and why, the panel shows a one-line "script: N lines" instead.
const deskScriptMin = 3

// deskFieldLabelW is the label column of what and why; continuation lines
// indent to it so they sit under the text.
const deskFieldLabelW = 6

// wrapField wraps value to the text column of a field drawn in width cells.
// It cuts nothing: capFields does that, only when the panel has no room.
func wrapField(value string, width int) []string {
	if value == "" {
		return nil
	}
	wrapped := strings.Split(ansi.Wrap(deskText(value), max(width-deskFieldLabelW, 10), ""), "\n")
	for i, l := range wrapped {
		wrapped[i] = strings.TrimRight(l, " ")
	}
	return wrapped
}

// fieldRoom is how many lines what and why may take together before the
// frame has no room for anything else: the window less the header, one
// footer line, the smallest queue panel, the focus border and the head.
// 0 means the window height is unknown and there is no limit.
func (f deskFrame) fieldRoom(width int) int {
	if f.height <= 0 {
		return 0
	}
	head := 2
	if f.tight {
		head = 1
	}
	return max(f.height-1-len(f.footerLines(theme.Styles{}, width))-deskQueueMin-2-head, 2)
}

// capFields keeps what and why whole unless together they exceed room lines
// (0 = no limit); textW is the text column. Then the longer one loses its last lines first, and its
// last kept line ends in "…".
func capFields(what, why []string, room, textW int) ([]string, []string) {
	if room <= 0 {
		return what, why
	}
	for len(what)+len(why) > room {
		long := &what
		if len(why) > len(what) {
			long = &why
		}
		if len(*long) <= 1 {
			break
		}
		*long = (*long)[:len(*long)-1]
		last := len(*long) - 1
		if !strings.HasSuffix((*long)[last], "…") {
			(*long)[last] = cut((*long)[last]+"…", textW)
		}
	}
	return what, why
}

// drawField draws "label  text" with the continuation lines indented under
// the text.
func drawField(st theme.Styles, label string, text lipgloss.Style, wrapped []string) []string {
	out := make([]string, len(wrapped))
	for i, l := range wrapped {
		lead := strings.Repeat(" ", deskFieldLabelW)
		if i == 0 {
			lead = st.Muted.Render(label + strings.Repeat(" ", deskFieldLabelW-len(label)))
		}
		out[i] = lead + text.Render(l)
	}
	return out
}

// focusState is the head line's second half.
func (f deskFrame) focusState(r queueRow) string {
	it := r.item
	switch r.kind {
	case rowWaiting:
		s := "unchanged since queued"
		if it.Meta.AddedAt != nil {
			s += " " + agoLabel(f.now, *it.Meta.AddedAt)
		}
		if it.Stale {
			s += " · stale"
		}
		if it.TTY {
			s += " · runs in this pane"
		}
		return s
	case rowRefused:
		return "refused: " + deskText(it.Refusal)
	case rowHeld:
		return "held: " + deskText(it.Hold)
	case rowRunning:
		if it.Started.IsZero() {
			return "starting"
		}
		return "running " + clock(f.now.Sub(it.Started))
	case rowLost:
		return "lost"
	case rowChanged:
		return "changed"
	}
	outcome := "ok"
	if it.ExitCode == nil {
		outcome = "no exit recorded"
	} else if *it.ExitCode != 0 {
		outcome = "exit " + strconv.Itoa(*it.ExitCode)
	}
	if !it.Started.IsZero() && !it.Ended.IsZero() {
		outcome += " · " + clock(it.Ended.Sub(it.Started))
	}
	return outcome + " · ended " + agoLabel(f.now, it.Ended)
}

// The next step for a lost run and a changed item, shared by the focus
// panel, y's reply and u's reply so the three cannot drift apart.
const (
	lostNext    = "s clears it · l shows its output"
	changedNext = "ask Claude to queue it again"
)

// stateNote is what happened to a lost or changed item and what to do next,
// in plain words; "" for every other row. Both hashes of a changed item are
// shown only when they are valid sha256 values, and the second only when it
// differs from the first.
func stateNote(r queueRow) string {
	switch r.kind {
	case rowLost:
		return "the desk stopped watching it mid-run, so it may have partly run · " + lostNext
	case rowChanged:
		m := r.item.Meta
		hashes := "its bytes changed after it was queued"
		if desk.ValidSHA256(m.SHA256) {
			hashes = "queued " + m.SHA256[:deskShortHash] + ", since changed"
			if desk.ValidSHA256(m.ChangedSHA256) && m.ChangedSHA256 != m.SHA256 {
				var was, now string
				// The queued bytes are gone, so their line count is all that
				// says how much changed (#1486).
				if m.Lines != nil && m.ChangedLines != nil {
					was = " (" + plural(*m.Lines, "line", "lines") + ")"
					now = " (" + plural(*m.ChangedLines, "line", "lines") + ")"
				}
				hashes = "queued " + m.SHA256[:deskShortHash] + was + ", now " + m.ChangedSHA256[:deskShortHash] + now
			}
		}
		return hashes + " · not run, moved to skipped · " + changedNext
	}
	return ""
}

// scriptLines returns the first n lines of a script that are neither blank
// nor comments, and how many more such lines follow.
func scriptLines(data []byte, n int) (shown []string, hidden int) {
	for _, l := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(l, "\r"))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if len(shown) < n {
			shown = append(shown, strings.TrimSuffix(l, "\r"))
			continue
		}
		hidden++
	}
	return shown, hidden
}

// failLines says why a run failed, in the room a waiting item's script
// preview takes (body+2 lines): a batch's failed step, then the last lines
// of the log, then the log hint when room is left (#1484). The log lines
// are already inert (FailTails); they are only cut to the panel.
func (f deskFrame) failLines(st theme.Styles, width int, it desk.Item, body int) []string {
	bar := st.Dim.Render("┆ ")
	hint := bar + st.Muted.Render("l to view the log")
	room := body + 2
	if body < deskScriptMin {
		room = 1
	}
	var out []string
	if step := failedStep(f.opts.Steps[it.Name]); step != "" {
		out = append(out, bar+st.Muted.Render("failed step ")+st.Danger.Render(deskText(step)))
	}
	tail := f.opts.FailTails[it.Name]
	avail := room - len(out)
	if len(tail) == 0 || avail <= 0 {
		if avail > 0 || len(out) == 0 {
			out = append(out, hint)
		}
		return out
	}
	// With room for a heading, the log's lines, and the hint, a script's
	// lines are headed as the log's; the hint keeps a line when there is
	// more than one, and the log's last line, its error, wins at one.
	if len(out) == 0 && avail >= 3 {
		out = append(out, bar+st.Muted.Render("log · its last lines"))
		avail--
	}
	n := min(len(tail), avail)
	if n == avail && avail > 1 {
		n--
	}
	w := max(deskTextW(width)-ansi.StringWidth("┆ "), 8)
	for _, l := range tail[len(tail)-n:] {
		out = append(out, bar+st.Fg.Render(failCut(l, w)))
	}
	if len(out) < room {
		out = append(out, hint)
	}
	return out
}

// failCutMark leads a line whose start was cut off: the panel shows such a
// line's end, where its error is, rather than its start. It is a NUL byte,
// which no real tail line can hold (pagerLines escapes control bytes), so a
// log line that itself starts with failCutGlyph is not taken for a cut one.
const failCutMark = "\x00"

// failCutGlyph is what the panel draws in place of failCutMark.
const failCutGlyph = "…"

// failCut cuts a log line to w cells. A line marked with failCutMark lost
// its start already, so it keeps its end, where the error is, instead, after
// failCutGlyph.
func failCut(l string, w int) string {
	rest, marked := strings.CutPrefix(l, failCutMark)
	if !marked {
		return cut(l, w)
	}
	l = failCutGlyph + rest
	if ansi.StringWidth(l) <= w {
		return cut(l, w)
	}
	keep := max(w-ansi.StringWidth(failCutGlyph), 0)
	return failCutGlyph + ansi.TruncateLeft(rest, ansi.StringWidth(rest)-keep, "")
}

// failedStep is the batch's first failed step, else its first cancelled
// step, or "" when it has neither.
func failedStep(steps []desk.StepStatus) string {
	for _, s := range steps {
		if s.State == desk.StepFailed {
			return s.ID
		}
	}
	for _, s := range steps {
		if s.State == desk.StepCancelled {
			return s.ID
		}
	}
	return ""
}

// batchLines lists a manifest's steps in wave order, each with its state's
// glyph: "┆ 1 ✓ build  make all".
func (f deskFrame) batchLines(st theme.Styles, name string, data []byte, n int) []string {
	bar := st.Dim.Render("┆ ")
	m, err := desk.LoadManifest(data, name+".manifest")
	if err != nil {
		return []string{bar + st.Danger.Render(deskText(err.Error()))}
	}
	state := map[string]string{}
	for _, s := range f.opts.Steps[name] {
		state[s.ID] = s.State
	}
	waves := m.Waves()
	out := []string{bar + st.Muted.Render("order ") + st.Fg.Render(deskText(desk.OrderLine(waves)))}
	total, shown := len(m.Steps), 0
	for wi, wave := range waves {
		for _, id := range wave {
			if shown == n {
				break
			}
			s, _ := m.Step(id)
			out = append(out, bar+st.Muted.Render(strconv.Itoa(wi+1)+" ")+stepGlyph(st, state[id])+" "+
				st.Fg.Render(padTo(deskText(id), 8))+" "+st.Muted.Render(deskText(s.Command)))
			shown++
		}
	}
	if hidden := total - shown; hidden > 0 {
		out = append(out, bar+st.Muted.Render(fmt.Sprintf("… %d more steps · v to view", hidden)))
	}
	return out
}

// lowerPanel is the panel under the focus: the timeline, or the history once
// h has asked for it. space is the lines it may take, or < 0 for as many as it
// needs (up to deskHistoryDefault rows). The history needs a panel's border
// and a row; the timeline needs room for a few entries, and below that it is
// one summary line, so the panels above it never give up rows for it.
func (f deskFrame) lowerPanel(st theme.Styles, width, space int) []string {
	if f.history {
		if space < 0 {
			return f.historyPanel(st, width, -1)
		}
		return f.historyPanel(st, width, max(space-2, 0)) // 0 drops it; < 0 would mean unbounded
	}
	entries := deskTimeline(f.snap)
	tl := f.tlView(width)
	if !f.timelineAdds() {
		if space == 0 {
			return nil
		}
		return []string{f.timelineSummary(st, width, entries)}
	}
	switch {
	case space < 0:
		return f.timelinePanel(st, width, tl, entries, min(len(tl.body(st, entries)), deskHistoryDefault))
	case space >= deskTimelineMin+2:
		return f.timelinePanel(st, width, tl, entries, space-2)
	case space >= 1:
		return []string{f.timelineSummary(st, width, entries)}
	}
	return nil
}

// lowerWant is the lines lowerPanel would use at a height that does not
// squeeze it: what the focus panel leaves alone before it grows.
func (f deskFrame) lowerWant(st theme.Styles, width int) int {
	if f.history {
		done := 0
		if f.snap != nil {
			done = len(f.snap.Done)
		}
		return min(max(done, 1), deskHistoryDefault) + 2
	}
	if !f.timelineAdds() {
		return 1
	}
	entries := deskTimeline(f.snap)
	return min(max(len(f.tlView(width).body(st, entries)), deskTimelineMin), deskHistoryDefault) + 2
}

// timelineAdds reports whether the timeline has anything the queue panel does
// not: an item that finished or was skipped. Until then a panel would only
// repeat the queue in the opposite order, so it is one line (#1490).
func (f deskFrame) timelineAdds() bool {
	return f.snap != nil && len(f.snap.Done)+len(f.snap.Skipped) > 0
}

// deskTimelineMin is the fewest rows the timeline panel is drawn with; under
// that the dashboard shows its one summary line.
const deskTimelineMin = 3

// tlView is the timeline frame the panel draws its lines from: no selection,
// and nothing marked new (that is the t hint's job).
func (f deskFrame) tlView(width int) tlFrame {
	return tlFrame{snap: f.snap, steps: f.opts.Steps, width: deskTextW(width), now: f.now, seen: f.now, cursor: -1, loose: f.roomy, panel: true}
}

// timelinePanel is the timeline in a panel: what needs the operator first,
// then the desk by day, newest first. A panel shorter than the timeline ends
// on how many entries it left out.
func (f deskFrame) timelinePanel(st theme.Styles, width int, tl tlFrame, entries []tlEntry, rows int) []string {
	rows = max(rows, 1)
	var content []string
	if len(entries) == 0 {
		content = []string{st.Muted.Render("nothing on the desk yet")}
	} else {
		content = tl.panelLines(st, entries, rows)
	}
	legend := ""
	if width >= deskWideMin {
		legend = st.Muted.Render("newest first")
	}
	return strings.Split(deskPanel(st, width, width, "timeline", legend, content), "\n")
}

// timelineSummary is the timeline as one line, for a window with no room for
// the panel, or a desk where the queue already shows everything. The header
// and the queue count what waits and runs.
func (f deskFrame) timelineSummary(st theme.Styles, width int, entries []tlEntry) string {
	if len(entries) == 0 {
		return cut(" "+st.Muted.Render("timeline · nothing on the desk yet"), width)
	}
	return cut(" "+st.Header.Render("timeline")+st.Muted.Render(" · "+plural(len(entries), "item", "items")+" · t to open"), width)
}

// historyPanel lists finished runs, most recent first. rows < 0 means up to
// deskHistoryDefault; 0 or less room than a panel needs drops the panel.
func (f deskFrame) historyPanel(st theme.Styles, width, rows int) []string {
	var done []desk.Item
	if f.snap != nil {
		done = f.snap.Done
	}
	if rows < 0 {
		rows = min(max(len(done), 1), deskHistoryDefault)
	}
	if rows < 1 {
		return nil
	}
	var content []string
	if len(done) == 0 {
		content = []string{st.Muted.Render("no finished runs yet")}
	}
	show := done
	if len(show) > rows {
		show = done[:rows-1]
	}
	var longest time.Duration
	for _, it := range show {
		if !it.Started.IsZero() && !it.Ended.IsZero() {
			longest = max(longest, it.Ended.Sub(it.Started))
		}
	}
	for _, it := range show {
		content = append(content, f.historyLine(st, width, it, longest))
	}
	if len(show) < len(done) {
		content = append(content, st.Muted.Render(fmt.Sprintf("… %d older", len(done)-len(show))))
	}
	// The bars have a legend, so they are not read as progress (#1107).
	legend := ""
	if width >= deskWideMin && len(done) > 0 {
		legend = st.Muted.Render("bar: run length, longest full")
	}
	return strings.Split(deskPanel(st, width, width, "history", legend, content), "\n")
}

func (f deskFrame) historyLine(st theme.Styles, width int, it desk.Item, longest time.Duration) string {
	cw := deskTextW(width)
	spark := 0
	if width >= deskWideMin {
		spark = 8
	}
	const outcomeW, ageW, durW = 16, 9, 7
	nameW := min(max(cw-2-spark-1-outcomeW-1-ageW-1-durW-1, 8), deskNameMax)
	glyph, outcome := st.OK.Render("✓"), st.OK.Render(padTo("ok", outcomeW))
	switch {
	case it.ExitCode == nil:
		glyph, outcome = st.Muted.Render("?"), st.Muted.Render(padTo("no exit recorded", outcomeW))
	case *it.ExitCode != 0:
		glyph, outcome = st.Danger.Render("✗"), st.Danger.Render(padTo("exit "+strconv.Itoa(*it.ExitCode), outcomeW))
	}
	dur, length := "-", time.Duration(0)
	if !it.Started.IsZero() && !it.Ended.IsZero() {
		length = it.Ended.Sub(it.Started)
		dur = clock(length)
	}
	line := glyph + " " + st.Fg.Render(padTo(cut(itemLabel(it.Name), nameW), nameW)) + " "
	if spark > 0 {
		cells := 0
		if longest > 0 && length > 0 {
			cells = max(1, int(float64(spark)*float64(length)/float64(longest)+0.5))
		}
		line += st.Dim.Render(padTo(strings.Repeat("▅", cells), spark)) + " "
	}
	return line + outcome + " " + st.Muted.Render(padTo(agoLabel(f.now, it.Ended), ageW)) + " " + st.Muted.Render(dur)
}

// hints is the key-hint footer for what is on screen, built by deskKeys.
// canRun is false in a window too small to show the focus panel.
func (f deskFrame) hints(st theme.Styles, width int, canRun bool) string {
	rows := f.rows()
	var sel queueRow
	if len(rows) > 0 {
		sel = rows[min(max(f.cursor, 0), len(rows)-1)]
	}
	var takes map[string]bool
	if sel.ask != nil {
		takes = askTakes(sel.ask.Ask)
	}
	return deskKeys(st, width, keyState{
		ask:     takes,
		rows:    len(rows) > 0,
		run:     canRun && len(rows) > 0 && sel.kind == rowWaiting,
		skip:    len(rows) > 0 && (sel.kind == rowWaiting || sel.kind == rowHeld || sel.kind == rowRefused || sel.kind == rowLost),
		undo:    f.canUndo,
		logs:    f.snap != nil && len(f.snap.Done)+len(f.snap.Running) > 0 && (len(rows) == 0 || rowHasLog(sel)),
		runs:    f.snap != nil && len(f.snap.Done)+len(f.snap.Running)+len(f.snap.Skipped) > 0,
		tlNew:   f.tlNew,
		history: f.history || (f.snap != nil && len(f.snap.Done) > 0),
	})
}

// rowHasLog reports whether l can open r's own log: a row that has not run
// has none, and l says so rather than open another item's (#1106), so the
// footer does not offer l on it (#1488).
// It is the timeline's hasRun, so the two cannot disagree on a row kind.
func rowHasLog(r queueRow) bool { return tlEntry{row: r}.hasRun() }

// keyState is what the keys can act on now.
type keyState struct {
	// ask is which answer keys the selected ask takes; nil when the selected
	// row is not an ask.
	ask                   map[string]bool
	rows, run, skip, undo bool
	logs, runs            bool
	// history is true when h has finished runs to show, or is showing them.
	history bool
	// tlNew is the timeline's new-entry count, shown on the t hint.
	tlNew int
}

// deskBinding is one dashboard key: its footer label, what ? says it does,
// and its place in the footer's drop order (0 is dropped last). The footer
// and the ? screen both come from deskBindings, so they cannot drift (#1108).
type deskBinding struct {
	key, label, help string
	prio             int
}

// deskBindings are the dashboard's keys in footer order.
var deskBindings = []deskBinding{
	{"y", "run", "run the selected item at once; check its short sha256 first", 2},
	{"s", "skip", "skip the selected item (u undoes it), or clear a lost run (asks first)", 3},
	{"u", "undo", "undo the last skip (repeat for earlier ones)", 7},
	{"v", "view", "view the selected item's script (the bytes y runs), or the whole ask", 5},
	{"l", "log", "view the selected run's log", 4},
	{"r", "run view", "open the run view: flow, events, replay", 8},
	{"t", "timeline", "open the timeline: what needs you, then everything on the desk by day, in plain words", 8},
	{"h", "history", "show the finished runs in place of the timeline panel; h again brings it back", 8},
	{"j/k", "move", "move the selection (also the arrow keys)", 9},
	{"?", "help", "show these keys", 1},
	{"q", "quit", "quit; detached runs keep running", 0},
}

// deskAskBindings are the keys that answer a selected ask, in footer order.
// There they replace y, and what r, l and s do on a script.
var deskAskBindings = []deskBinding{
	{"d", "done", "mark the ask done; enter confirms", 2},
	{"r", "reply", "reply with text; enter sends", 3},
	{"l", "link", "answer with an http or https link; enter sends", 4},
	{"s", "snooze", "snooze: 1 one hour, 2 four hours, 3 until 9:00 tomorrow, 4 one week", 5},
}

// deskAskKeysHead introduces deskAskBindings in the ? screen and --help.
const deskAskKeysHead = "On an ask, y does nothing and these answer it (only what its agent allowed):"

// deskKeys is the key-hint footer from deskBindings; with an ask selected,
// from deskAskBindings and the keys an ask shares with a script. A key shows
// only when it can act on what is on screen (#1107), and a narrow window drops
// the least important first with the shared fitHints: q quit always stays, and
// ? help until the window is very narrow (#1108). u shows only with a skip
// to undo, l and r only once something has run.
func deskKeys(st theme.Styles, width int, s keyState) string {
	gated := map[string]bool{"y": s.run, "s": s.skip, "u": s.undo, "v": s.rows, "l": s.logs, "r": s.runs, "t": s.rows || s.runs, "h": s.history, "j/k": s.rows}
	var hints []string
	var shown []deskBinding
	bindings := deskBindings
	if s.ask != nil {
		maps.Copy(gated, s.ask)
		bindings = slices.Clone(deskAskBindings)
		for _, b := range deskBindings {
			if _, answers := deskAskKinds[b.key]; b.key != "y" && !answers {
				bindings = append(bindings, b)
			}
		}
	}
	for _, b := range bindings {
		if ok, isGated := gated[b.key]; isGated && !ok {
			continue
		}
		label := st.Muted.Render(b.label)
		if b.key == "t" && s.tlNew > 0 {
			// What is new since the operator last looked, so the timeline is
			// worth opening (and is not, when this is absent).
			label += " " + st.Accent.Render("• "+strconv.Itoa(s.tlNew)+" new")
		}
		hints = append(hints, st.Accent.Render(b.key)+" "+label)
		shown = append(shown, b)
	}
	prio := make([]int, len(shown))
	for i := range prio {
		prio[i] = i
	}
	slices.SortStableFunc(prio, func(a, b int) int { return shown[a].prio - shown[b].prio })
	return " " + fitHints(width-1, hints, prio)
}

// deskKeyLines is the ? screen: every key and what it does, from
// deskBindings and deskAskBindings.
func deskKeyLines() []string {
	var lines []string
	for _, b := range deskBindings {
		lines = append(lines, fmt.Sprintf("%-4s %s", b.key, b.help))
	}
	lines = append(lines, "", deskAskKeysHead)
	for _, b := range deskAskBindings {
		lines = append(lines, fmt.Sprintf("%-4s %s", b.key, b.help))
	}
	return lines
}

// DeskKeysHelp is the dashboard's keys for `desk --help`, from deskBindings
// and deskAskBindings: the tables the footer and the ? screen are drawn from, so --help cannot
// drift from them (#1159). Each key starts an indented line, and its text
// wraps under itself within width columns.
func DeskKeysHelp(width int) string {
	const indent = "  "
	var out []string
	for i, b := range slices.Concat(deskBindings, deskAskBindings) {
		if i == len(deskBindings) {
			out = append(out, indent+deskAskKeysHead)
		}
		head := indent + fmt.Sprintf("%-4s ", b.key)
		pad := strings.Repeat(" ", len(head))
		for i, l := range strings.Split(ansi.Wordwrap(b.help, max(width-len(head), 20), ""), "\n") {
			if i == 0 {
				out = append(out, head+l)
				continue
			}
			out = append(out, pad+l)
		}
	}
	return strings.Join(out, "\n")
}

// runningCount is how many runs are going now: running items that are not
// lost.
func (f deskFrame) runningCount() int {
	n := 0
	if f.snap != nil {
		for _, it := range f.snap.Running {
			if it.State != desk.StateLost {
				n++
			}
		}
	}
	return n
}
