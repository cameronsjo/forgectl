// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package credsui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/creds"
	"github.com/cameronsjo/forgectl/internal/theme"
)

var testNow = time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)

func testEntries() []creds.Entry {
	return []creds.Entry{
		{Name: "app.both", Store: "s.sops.yaml", Who: creds.WhoSelf},
		{Name: "app.master", Store: "s.sops.yaml", Who: creds.WhoLocked, Note: "Data is unreadable without it."},
		{Name: "app.provider", Store: "s.sops.yaml", Who: creds.WhoYou, Change: "slot", From: "Example, Settings", Expires: "2027-01-10", Readers: []string{"web"}},
		{Name: "app.token", Store: "s.sops.yaml", Who: creds.WhoSelf, Change: "slot", Make: creds.MakeHex32, Readers: []string{"door", "worker"}, Changed: creds.Date{At: testNow.AddDate(0, -7, 0), OrEarlier: true}},
	}
}

func open(t *testing.T, w, h int) model {
	t.Helper()
	next, _ := newModel(testEntries(), theme.Default(), testNow).Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(model)
}

func press(t *testing.T, m model, keys ...tea.KeyPressMsg) (model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(k)
		m = next.(model)
	}
	return m, cmd
}

func text(s string) []tea.KeyPressMsg {
	var keys []tea.KeyPressMsg
	for _, r := range s {
		keys = append(keys, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return keys
}

func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func shown(m model) string { return ansi.Strip(m.View().Content) }

func TestScreen_ShowsTheSelectedOne(t *testing.T) {
	m := open(t, 100, 30)
	m, _ = press(t, m, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown})
	out := shown(m)
	for _, want := range []string{"4 by name, never a value", "! 1 expired or about to", "[all 4]", "needs you 1", "> app.provider    one step", "app.master      locked", "app.both        by hand", "once you make a new one at Example, Settings", "<2026-05-27"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestScreen_EnterHandsTheNameBack(t *testing.T) {
	m, cmd := press(t, open(t, 100, 30), append(text("/tok"), tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyEnter})...)
	if m.chosen != "app.token" || !quits(cmd) {
		t.Errorf("chosen = %q, quits = %v", m.chosen, quits(cmd))
	}
}

func TestScreen_EnterOnALockedOneStays(t *testing.T) {
	m, cmd := press(t, open(t, 100, 30), tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.chosen != "" || quits(cmd) {
		t.Fatal("a locked credential was handed back")
	}
	if out := shown(m); !strings.Contains(out, "app.master can't be replaced from here") || !strings.Contains(out, "by hand only") {
		t.Errorf("it doesn't say why:\n%s", out)
	}
}

func TestScreen_Groups(t *testing.T) {
	m, _ := press(t, open(t, 100, 30), tea.KeyPressMsg{Code: tea.KeyTab})
	if out := shown(m); !strings.Contains(out, "[needs you 1]") || strings.Contains(out, "app.token") {
		t.Errorf("not only that group:\n%s", out)
	}
	m, _ = press(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if out := shown(m); !strings.Contains(out, "[locked 1]") {
		t.Errorf("shift+tab from the first group is not the last one:\n%s", out)
	}
}

func TestScreen_FilterByReaderAndEsc(t *testing.T) {
	m, _ := press(t, open(t, 100, 30), text("/worker")...)
	if rows := m.visible(); len(rows) != 1 || rows[0].Name != "app.token" {
		t.Errorf("rows = %v", rows)
	}
	m, cmd := press(t, m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if len(m.visible()) != 4 || quits(cmd) {
		t.Error("esc did not just clear the filter")
	}
	m, _ = press(t, m, text("/zzz")...)
	if !strings.Contains(shown(m), "no name matches") {
		t.Error("an empty list says nothing")
	}
	if _, cmd := press(t, m, tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyEnter}); quits(cmd) {
		t.Error("enter on an empty list quit")
	}
}

func TestScreen_FitsTheWindow(t *testing.T) {
	for _, size := range [][2]int{{160, 50}, {100, 30}, {80, 24}, {50, 20}, {30, 18}} {
		m := open(t, size[0], size[1])
		lines := strings.Split(shown(m), "\n")
		if len(lines) > size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, l := range lines {
			if ansi.StringWidth(l) > size[0] {
				t.Errorf("%v: %d cells: %q", size, ansi.StringWidth(l), l)
			}
		}
	}
}

func TestScreen_ScrollsWithTheCursor(t *testing.T) {
	var many []creds.Entry
	for i := range 60 {
		many = append(many, creds.Entry{Name: "app.k" + string(rune('a'+i/26)) + string(rune('a'+i%26)), Who: creds.WhoSelf})
	}
	next, _ := newModel(many, theme.Default(), testNow).Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ := press(t, next.(model), tea.KeyPressMsg{Code: 'G', Text: "G"})
	if !strings.Contains(shown(m), "> app.kch") {
		t.Errorf("the last row is not in view:\n%s", shown(m))
	}
	m, _ = press(t, m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	if !strings.Contains(shown(m), "> app.kaa") {
		t.Error("the first row is not in view")
	}
}

func TestScreen_DrawsNothingUnsafe(t *testing.T) {
	bad := creds.Entry{Name: "app.\x1b[2Jx\u202e", Who: creds.WhoYou, Note: "a\x1b]0;title\x07b", Readers: []string{"r\nr"}}
	next, _ := newModel([]creds.Entry{bad}, theme.Default(), testNow).Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	// The styled text, because stripping would hide an escape that got through.
	raw := next.(model).View().Content
	if strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x07") {
		t.Errorf("an escape sequence reached the terminal: %q", raw)
	}
	out := shown(next.(model))
	if strings.ContainsAny(out, "\x1b\x07\u202e") || strings.Contains(out, "\nr\n") {
		t.Errorf("control characters reached the screen: %q", out)
	}
}
