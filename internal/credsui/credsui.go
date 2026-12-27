// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package credsui is the screen `forgectl creds` opens: every credential by
// name on top, and what is known about the selected one below. It changes
// nothing itself. Enter hands a name back, and the caller runs the replacement
// once the terminal is free.
package credsui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/cameronsjo/forgectl/internal/creds"
	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const (
	filterMax    = 64
	fieldMax     = 200
	detailHeight = 8
	defaultCols  = 100
	defaultRows  = 30
)

// GroupLabel names a group the way the screen and the table show it.
func GroupLabel(w creds.Who) string {
	switch w {
	case creds.WhoYou:
		return "needs you"
	case creds.WhoSelf:
		return "by itself"
	case creds.WhoRemove:
		return "remove"
	case creds.WhoLocked:
		return "locked"
	case creds.WhoSetting:
		return "setting"
	default:
		return "unsorted"
	}
}

type model struct {
	theme  theme.Theme
	styles theme.Styles
	now    time.Time

	all    []creds.Entry
	groups []creds.Who // the groups that have entries; index 0 on screen is "all"
	group  int

	filter    []rune
	filtering bool

	cursor, offset int
	width, height  int
	footer         string

	chosen string
}

// Run shows the screen until the operator quits. It returns the name to
// replace, or "" when there is nothing to do.
func Run(ctx context.Context, entries []creds.Entry, th theme.Theme) (string, error) {
	final, err := tea.NewProgram(newModel(entries, th, time.Now()), keymap.ProgramOptions(ctx)...).Run()
	if err != nil {
		return "", err
	}
	if m, ok := final.(model); ok {
		return m.chosen, nil
	}
	return "", nil
}

func newModel(entries []creds.Entry, th theme.Theme, now time.Time) model {
	m := model{theme: th, styles: th.Styles(), now: now, all: entries, width: defaultCols, height: defaultRows}
	for _, g := range creds.Groups() {
		if m.count(g) > 0 {
			m.groups = append(m.groups, g)
		}
	}
	return m
}

func (m model) count(g creds.Who) int {
	n := 0
	for _, e := range m.all {
		if e.Who == g {
			n++
		}
	}
	return n
}

// Init asks for the background colour where that is safe.
func (m model) Init() tea.Cmd {
	env := theme.Env{
		StdinTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		StdoutTTY: term.IsTerminal(int(os.Stdout.Fd())),
		Term:      os.Getenv("TERM"),
		NoColor:   os.Getenv("NO_COLOR") != "",
	}
	if theme.ShouldProbe(m.theme.Mode(), env) {
		return tea.RequestBackgroundColor
	}
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch t := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = t.Width, t.Height
	case tea.BackgroundColorMsg:
		if m.theme.Mode() == theme.ModeAuto {
			m.theme = m.theme.WithDark(t.IsDark())
			m.styles = m.theme.Styles()
		}
	case tea.PasteMsg:
		if m.filtering {
			m.typeFilter(t.Content)
		}
	case tea.KeyPressMsg:
		m, cmd = m.key(t)
	}
	m.scroll()
	return m, cmd
}

func (m model) key(k tea.KeyPressMsg) (model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.filtering {
		switch key {
		case "enter":
			m.filtering = false
		case "esc":
			m.filtering, m.filter, m.cursor = false, nil, 0
		case "backspace":
			if len(m.filter) > 0 {
				m.filter, m.cursor = m.filter[:len(m.filter)-1], 0
			}
		case "up":
			m.cursor--
		case "down":
			m.cursor++
		default:
			if k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
				m.typeFilter(k.Text)
			}
		}
		return m, nil
	}
	m.footer = ""
	switch key {
	case "q":
		return m, tea.Quit
	case "esc":
		if len(m.filter) == 0 {
			return m, tea.Quit
		}
		m.filter, m.cursor = nil, 0
	case "/":
		m.filtering = true
	case "tab", "right", "l":
		m.group, m.cursor = (m.group+1)%(len(m.groups)+1), 0
	case "shift+tab", "left", "h":
		m.group, m.cursor = (m.group+len(m.groups))%(len(m.groups)+1), 0
	case "up", "k":
		m.cursor--
	case "down", "j":
		m.cursor++
	case "pgup":
		m.cursor -= m.listHeight()
	case "pgdown":
		m.cursor += m.listHeight()
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = len(m.all)
	case "enter", "r":
		e, ok := m.selected()
		if !ok {
			return m, nil
		}
		if err := e.CanReplace(); err != nil {
			// The detail pane already says why, so this only answers the key.
			m.footer = m.styles.Warn.Render("! " + safe(e.Name) + " can't be replaced from here")
			return m, nil
		}
		m.chosen = e.Name
		return m, tea.Quit
	}
	return m, nil
}

// typeFilter adds typed or pasted text, without control and bidi runes.
func (m *model) typeFilter(s string) {
	for _, r := range s {
		if len(m.filter) < filterMax && !termsafe.IsUnsafeTerminalRune(r) {
			m.filter = append(m.filter, r)
		}
	}
	m.cursor = 0
}

// visible is the rows of the chosen group that match the filter, by name or by
// what reads them.
func (m model) visible() []creds.Entry {
	needle := strings.ToLower(string(m.filter))
	var out []creds.Entry
	for _, e := range m.all {
		if m.group > 0 && e.Who != m.groups[m.group-1] {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(e.Name+"\x00"+strings.Join(e.Readers, "\x00")), needle) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (m model) selected() (creds.Entry, bool) {
	rows := m.visible()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return creds.Entry{}, false
	}
	return rows[m.cursor], true
}

// listHeight is the rows left after the header, the groups, the column titles,
// the detail pane with its rule, and the two footer lines.
func (m model) listHeight() int {
	return max(m.height-4-(detailHeight+1)-2, 3)
}

func (m *model) scroll() {
	n, room := len(m.visible()), m.listHeight()
	m.cursor = max(min(m.cursor, n-1), 0)
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+room {
		m.offset = m.cursor - room + 1
	}
	m.offset = max(min(m.offset, n-room), 0)
}

func safe(s string) string { return termsafe.SafeLineMax(s, fieldMax) }

func cell(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

func (m model) View() tea.View {
	lines := []string{m.header(), m.tabs(), ""}
	lines = append(lines, m.list()...)
	lines = append(lines, m.styles.Dim.Render(strings.Repeat("─", max(m.width, 1))))
	lines = append(lines, m.detail()...)
	lines = append(lines, m.foot()...)
	v := tea.NewView(lipgloss.NewStyle().MaxWidth(max(m.width, 1)).Render(strings.Join(lines, "\n")))
	v.AltScreen = true
	return v
}

func (m model) header() string {
	soon := 0
	for _, e := range m.all {
		if e.ExpiresSoon(m.now) {
			soon++
		}
	}
	out := m.styles.Header.Render("credentials") + m.styles.Muted.Render(fmt.Sprintf("  %d by name, never a value", len(m.all)))
	if soon > 0 {
		out += "  " + m.styles.Warn.Render(fmt.Sprintf("! %d expired or about to", soon))
	}
	return out
}

func (m model) tabs() string {
	parts := make([]string, 0, len(m.groups)+1)
	tab := func(i int, label string, n int) {
		text := fmt.Sprintf("%s %d", label, n)
		if i == m.group {
			parts = append(parts, m.styles.Selected.Render("["+text+"]"))
			return
		}
		parts = append(parts, m.styles.Muted.Render(" "+text+" "))
	}
	tab(0, "all", len(m.all))
	for i, g := range m.groups {
		tab(i+1, GroupLabel(g), m.count(g))
	}
	return strings.Join(parts, " ")
}

// columns shares the width out: the name first, then what reads it, and the
// dates only where they fit.
func (m model) columns() (name, replace, changed, expires, readers int) {
	const lead = 2
	name = 14
	for _, e := range m.all {
		name = max(name, ansi.StringWidth(safe(e.Name)))
	}
	name = min(name, 44, max(m.width-lead, 14))
	left := m.width - lead - name
	if left >= 10 {
		replace = 8
		left -= replace + 2
	}
	if left >= 14 {
		changed = 12
		left -= changed + 2
	}
	if left >= 14 {
		expires = 12
		left -= expires + 2
	}
	if left >= 12 {
		readers = left - 2
	}
	return name, replace, changed, expires, readers
}

func (m model) list() []string {
	name, replace, changed, expires, readers := m.columns()
	title := "  " + cell("name", name)
	for _, c := range []struct {
		text string
		w    int
	}{{"replace", replace}, {"changed", changed}, {"expires", expires}, {"used by", readers}} {
		if c.w > 0 {
			title += "  " + cell(c.text, c.w)
		}
	}
	lines := []string{m.styles.Dim.Render(title)}
	rows, room := m.visible(), m.listHeight()
	for i := m.offset; i < len(rows) && i < m.offset+room; i++ {
		e := rows[i]
		mark, style := "  ", m.styles.Fg
		if i == m.cursor {
			mark, style = m.styles.Accent.Render("> "), m.styles.Selected
		}
		line := mark + style.Render(cell(safe(e.Name), name))
		if replace > 0 {
			label, look := m.replaceable(e)
			line += "  " + look.Render(cell(label, replace))
		}
		if changed > 0 {
			line += "  " + m.styles.Muted.Render(cell(shortDate(e.Changed), changed))
		}
		if expires > 0 {
			line += "  " + m.expiry(e).Render(cell(safe(e.Expires), expires))
		}
		if readers > 0 {
			line += "  " + m.styles.Muted.Render(cell(safe(strings.Join(e.Readers, ", ")), readers))
		}
		lines = append(lines, line)
	}
	if len(rows) == 0 {
		lines = append(lines, m.styles.Muted.Render("  no name matches"))
	}
	for len(lines) < room+1 {
		lines = append(lines, "")
	}
	return lines
}

// replaceable is HowTo in a word or two, for the list.
func (m model) replaceable(e creds.Entry) (string, lipgloss.Style) {
	switch {
	case e.CanReplace() == nil:
		return "one step", m.styles.OK
	case e.Who == creds.WhoLocked:
		return "locked", m.styles.Warn
	case e.Hold != "":
		return "on hold", m.styles.Warn
	case e.Who == creds.WhoSetting || e.Who == creds.WhoRemove:
		return "-", m.styles.Dim
	default:
		return "by hand", m.styles.Muted
	}
}

// shortDate marks "or earlier" with a leading <, so the column stays narrow. The
// detail pane says it in words.
func shortDate(d creds.Date) string {
	if d.At.IsZero() {
		return "-"
	}
	day := d.At.Local().Format("2006-01-02")
	if d.OrEarlier {
		return "<" + day
	}
	return day
}

func (m model) expiry(e creds.Entry) lipgloss.Style {
	if e.ExpiresSoon(m.now) {
		return m.styles.Warn
	}
	return m.styles.Muted
}

func (m model) detail() []string {
	lines := make([]string, 0, detailHeight)
	if e, ok := m.selected(); ok {
		lines = append(lines, m.styles.Header.Render(safe(e.Name)))
		row := func(label, text string, style lipgloss.Style) {
			if text != "" {
				lines = append(lines, m.styles.Dim.Render(cell(label, 10))+style.Render(text))
			}
		}
		for _, r := range Facts(e) {
			style := m.styles.Fg
			if r.Label == "expires" {
				style = m.expiry(e)
			}
			row(r.Label, r.Text, style)
		}
	}
	if len(lines) > detailHeight {
		lines = lines[:detailHeight]
	}
	for len(lines) < detailHeight {
		lines = append(lines, "")
	}
	return lines
}

// Fact is one line about a credential.
type Fact struct{ Label, Text string }

// Facts is what is known about a credential, in the order to read it. The
// screen and `creds show` both print it.
func Facts(e creds.Entry) []Fact {
	readers := "no template reads it by name"
	if len(e.Readers) > 0 {
		readers = strings.Join(e.Readers, ", ")
	}
	facts := []Fact{
		{"replace", HowTo(e)},
		{"used by", readers},
		{"changed", e.Changed.String()},
		{"expires", e.Expires},
		{"lives in", e.Store},
		{"note", e.Note},
	}
	out := facts[:0]
	for _, f := range facts {
		if f.Text != "" {
			out = append(out, Fact{f.Label, safe(f.Text)})
		}
	}
	return out
}

// HowTo says in one line how a credential is replaced.
func HowTo(e creds.Entry) string {
	switch {
	case e.Who == creds.WhoSetting:
		return "not a secret, it only lives here"
	case e.Who == creds.WhoLocked:
		return "locked: by hand only, since a wrong move locks you out or makes data unreadable"
	case e.Hold != "":
		return "on hold: " + e.Hold
	case e.Who == creds.WhoRemove:
		return "better removed than replaced"
	case e.Who == creds.WhoUnsorted:
		return "add its line to " + creds.CatalogFile + " first"
	case !e.Slot():
		return "by hand for now, since more than one place has to change"
	case e.Make != "":
		return "in one step, with a new value made here"
	case e.From != "":
		return "in one step, once you make a new one at " + e.From
	default:
		return "in one step, once you have the new value"
	}
}

func (m model) foot() []string {
	first := m.footer
	switch {
	case m.filtering:
		first = m.styles.Accent.Render("/ ") + m.styles.Fg.Render(safe(string(m.filter))) + m.styles.Accent.Render("▏")
	case first == "" && len(m.filter) > 0:
		first = m.styles.Muted.Render("filter: " + safe(string(m.filter)) + " (esc clears)")
	}
	hints := "↑↓ move   tab group   / filter   enter replace   q quit"
	switch {
	case m.filtering:
		hints = "type to filter   enter keep   esc clear"
	case m.width < ansi.StringWidth(hints):
		hints = "tab group  / filter  enter  q"
	}
	return []string{first, m.styles.Muted.Render(hints)}
}
