// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// The asks half of the desk dashboard (#1481): reading the asks log and
// drawing an open ask as a queue row and in the focus panel. Answering one is
// the model's part (desk_asks_unix.go). Every string an agent wrote (titles,
// steps, links, names) is untrusted and goes through termsafe before it is
// drawn.

// DeskAsksStore is the part of the asks store the dashboard uses.
type DeskAsksStore interface {
	ReadFrom(off int64) ([]ask.Record, int64, int, error)
	Respond(ctx context.Context, r ask.Response) (ask.Item, ask.Response, error, error)
}

// deskFPS is how often bubbletea looks for a new frame to write for the
// dashboard. Its default of 60 wakes an idle desk 60 times a second, about 1%
// of a core by itself (#1803). At 20 a new frame is written within 50ms.
const deskFPS = 20

// deskAskLog follows the asks log: each read takes only what the log gained.
// Scans run off the update loop, and one that timed out can still be going
// when the next starts, so a lock guards it.
type deskAskLog struct {
	store DeskAsksStore

	mu      sync.Mutex
	records []ask.Record
	offset  int64
	// logFile is the log file last read. replacing is set from when another
	// file took its place until that one is read.
	logFile   os.FileInfo
	replacing bool
	bad       int
	items     []ask.Item
}

// LoadDeskAsks reads the store once: the open asks, most urgent first, and
// what is wrong with the log, or "".
func LoadDeskAsks(store DeskAsksStore, now time.Time) (open []ask.Item, note string) {
	return (&deskAskLog{store: store}).open(now)
}

// open reads what the log gained and returns the asks open at now, most
// urgent first, and one inert line on what could not be read, or "". When a
// read fails the asks read so far stand.
func (l *deskAskLog) open(now time.Time) ([]ask.Item, string) {
	if l == nil || l.store == nil {
		return nil, ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed, err := l.read()
	// A snooze ends by the clock alone, with nothing new in the log.
	if changed || slices.ContainsFunc(l.items, func(it ask.Item) bool {
		return it.SnoozedUntil != nil && !it.SnoozedUntil.After(now)
	}) {
		l.items = ask.Fold(l.records, now)
	}
	byBucket, _, _ := ask.Grouped(l.items)
	var open []ask.Item
	for _, b := range ask.Buckets {
		open = append(open, byBucket[b]...)
	}
	switch {
	case err != nil:
		return open, "cannot read the asks log: " + termsafe.SafeLineMax(err.Error(), 160)
	case l.bad > 0:
		return open, plural(l.bad, "asks log line", "asks log lines") + " could not be read and were skipped"
	}
	return open, ""
}

// read takes what the log gained since the last read, and reports whether
// the records changed.
func (l *deskAskLog) read() (bool, error) {
	replaced := l.logReplaced()
	from := l.offset
	if replaced {
		from = 0
	}
	recs, next, bad, err := l.store.ReadFrom(from)
	if from > 0 && (err != nil || next < from) {
		// The log is shorter than what was read of it.
		replaced = true
		recs, next, bad, err = l.store.ReadFrom(0)
	}
	if err != nil {
		return false, err
	}
	if replaced {
		// The operator moved the log aside. Its asks no longer take an
		// answer, so show only what the log there now holds.
		l.records, l.bad = nil, 0
	}
	l.replacing = false
	l.bad += bad
	l.records = append(l.records, recs...)
	l.offset = next
	return replaced || len(recs) > 0, nil
}

// logReplaced reports whether the log is another file than at the last read,
// or gone, for a store that says where its log is. The file is checked before
// it is read: one swapped in between is seen on the next read.
func (l *deskAskLog) logReplaced() bool {
	p, ok := l.store.(interface{ LogPath() string })
	if !ok {
		return false
	}
	fi, err := os.Lstat(p.LogPath())
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) && l.offset > 0
	}
	if l.logFile != nil && !os.SameFile(l.logFile, fi) {
		l.replacing = true
	}
	l.logFile = fi
	return l.replacing
}

// askRow is it as a queue row. The row's item carries only the ask's id, so
// the cursor can follow it: with no sha256 there is nothing y could run.
func askRow(it ask.Item) queueRow {
	return queueRow{kind: rowAsk, item: desk.Item{Name: it.Ask.ID}, ask: &it}
}

// deskQueue is the queue panel's rows: deskRows, with the open asks after
// the pending scripts, so everything that needs the operator comes first and
// a waiting script is still what the desk opens on.
func deskQueue(snap *desk.Snapshot, asks []ask.Item, now time.Time) []queueRow {
	rows := deskRows(snap, now)
	if snap == nil || len(asks) == 0 {
		return rows
	}
	add := make([]queueRow, len(asks))
	for i, it := range asks {
		add[i] = askRow(it)
	}
	return slices.Insert(rows, len(snap.Pending), add...)
}

// askQueueLine draws an ask's queue row: its bucket and its title, which
// takes the columns a script's name and WHAT do.
func askQueueLine(st theme.Styles, width int, a ask.Ask, selected bool) string {
	glyph, label, look := rowLook(st, rowAsk)
	pick, title := "  ", st.Fg
	if selected {
		pick, title = st.Accent.Render("▸ "), st.Selected
	}
	lead := pick + look(glyph) + " " + look(padTo(label, 8)) + " " + st.Muted.Render(deskText(string(a.Bucket))+" · ")
	return lead + title.Render(cut(deskText(a.Title), max(deskTextW(width)-ansi.StringWidth(lead), 1)))
}

// askFocusLines is the focus panel for an ask: its whole title, who asked and
// when, then up to body lines of its steps and links. The title gives way
// only to a window with no room for it, and then ends in "…".
func (f deskFrame) askFocusLines(st theme.Styles, width int, it ask.Item, body int) []string {
	a, w := it.Ask, deskTextW(width)
	title := wrapSafe(a.Title, w)
	title, _ = capFields(title, nil, f.fieldRoom(width), w)
	var lines []string
	for _, l := range title {
		lines = append(lines, st.Selected.Render(l))
	}
	meta := deskText(a.Bucket.Label())
	if a.From != "" {
		meta += " · from " + capSafe(a.From, 40)
	}
	lines = append(lines, st.Muted.Render(meta+" · asked "+agoLabel(f.now, a.At)))
	if body == 0 {
		return lines
	}
	bar := st.Dim.Render("┆ ")
	var text []string
	for _, raw := range askBody(a) {
		text = append(text, wrapSafe(raw, max(w-2, 8))...)
	}
	for _, l := range text[:min(body, len(text))] {
		lines = append(lines, bar+st.Fg.Render(l))
	}
	if hidden := len(text) - body; hidden > 0 {
		lines = append(lines, bar+st.Muted.Render(fmt.Sprintf("… %s · v to view", plural(hidden, "more line", "more lines"))))
	}
	return lines
}

// askBody is an ask's steps and links as raw lines. They are untrusted: the
// caller makes them inert.
func askBody(a ask.Ask) []string {
	var out []string
	if a.Steps != "" {
		out = strings.Split(a.Steps, "\n")
	}
	for _, l := range a.Links {
		line := l.URL
		if l.Label != "" {
			line = l.Label + ": " + l.URL
		}
		// A look-alike Unicode host reads as the real one; show the punycode
		// name a browser will open beside it.
		if host := ask.DisplayHost(l.URL); host != "" && !strings.Contains(l.URL, host) {
			line += " (" + host + ")"
		}
		out = append(out, line)
	}
	return out
}

// askPagerLines is the whole ask for the v pager, inert.
func askPagerLines(it ask.Item) []string {
	a := it.Ask
	meta := a.ID + " · " + a.Bucket.Label()
	if a.From != "" {
		meta += " · from " + a.From
	}
	if a.Notify != "" {
		meta += " · notifies " + a.Notify
	}
	raw := append([]string{a.Title, meta, ""}, askBody(a)...)
	for _, n := range it.Notified {
		if !n.OK {
			raw = append(raw, "notify to "+n.Address+" failed: "+n.Error)
		}
	}
	out := make([]string, len(raw))
	for i, l := range raw {
		out[i] = termsafe.SafeLine(strings.ReplaceAll(l, "\t", "    "))
	}
	return out
}

// deskAskKinds is the answer each key gives when an ask is selected.
var deskAskKinds = map[string]ask.Kind{"d": ask.KindDone, "r": ask.KindReply, "l": ask.KindLink, "s": ask.KindSnooze}

// askTakes is which answer keys the ask takes: only the kinds its asker
// allowed.
func askTakes(a ask.Ask) map[string]bool {
	takes := map[string]bool{}
	for k, kind := range deskAskKinds {
		takes[k] = a.Allows(kind)
	}
	return takes
}

// respondedStatus is the one-line outcome of a recorded answer, and whether
// it is a warning.
func respondedStatus(item ask.Item, resp ask.Response, notifyErr error) (string, bool) {
	verb := map[ask.Kind]string{ask.KindDone: "marked done", ask.KindReply: "replied to", ask.KindLink: "sent a link to", ask.KindSnooze: "snoozed"}[resp.Kind]
	s := verb + " " + termsafe.SafeLineMax(resp.Ask, 40)
	if resp.Kind == ask.KindSnooze && resp.Until != nil {
		s += " until " + resp.Until.Local().Format("Mon 15:04")
	}
	switch {
	case notifyErr != nil:
		return s + "; notify failed: " + termsafe.SafeLineMax(notifyErr.Error(), 120), true
	case item.Ask.Notify != "":
		return s + " (notified " + termsafe.SafeLineMax(item.Ask.Notify, 40) + ")", false
	}
	return s + " (no terminal to notify; the agent reads it with desk watch --responses)", false
}

// snoozeChoice maps the snooze prompt's keys to an end time.
func snoozeChoice(key string, now time.Time) (time.Time, bool) {
	switch key {
	case "1":
		return now.Add(time.Hour), true
	case "2":
		return now.Add(4 * time.Hour), true
	case "3":
		l := now.Local()
		return time.Date(l.Year(), l.Month(), l.Day()+1, 9, 0, 0, 0, l.Location()), true
	case "4":
		return now.Add(7 * 24 * time.Hour), true
	}
	return time.Time{}, false
}

// promptLines draws a prompt and its choices, wrapping between choices so
// every choice stays on screen; continuation lines are indented two cells.
func promptLines(style lipgloss.Style, lead string, choices []string, width int) []string {
	var out []string
	line := lead
	for i, c := range choices {
		sep := " · "
		if i == 0 {
			sep = " "
		}
		if line != "  " && ansi.StringWidth(line+sep+c) > width {
			out = append(out, line)
			line, sep = "  ", ""
		}
		line += sep + c
	}
	out = append(out, line)
	for i, l := range out {
		out[i] = style.Render(l)
	}
	return out
}

// wrapSafe makes untrusted text inert and wraps it to width. It always
// returns at least one line.
func wrapSafe(s string, width int) []string {
	s = strings.ReplaceAll(s, "\t", "    ")
	// One steps line is at most ask.MaxSteps bytes; 4096 runes is far past
	// any line a person reads, and the cap keeps the print bounded.
	safe := termsafe.SafeLineMax(s, 4096)
	wrapped := ansi.Wordwrap(safe, width, " ")
	return strings.Split(ansi.Hardwrap(wrapped, width, true), "\n")
}
