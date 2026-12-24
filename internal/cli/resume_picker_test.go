package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/keymap"
	"github.com/cameronsjo/forgectl/internal/resume"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func pickerSessions() []resume.Session {
	now := time.Now()
	return []resume.Session{
		{ID: "00000000-0000-4000-8000-000000000000", Repo: "alpha", Branch: "main", LastPrompt: "Fix the flaky retry logic in the scheduler", LastActive: now.Add(-13 * time.Minute)},
		{ID: "00000001-0000-4000-8000-000000000001", Repo: "beta", Branch: "feat/a-long-branch-name", Name: "release prep", LastPrompt: "other", LastActive: now.Add(-4 * time.Hour)},
		{ID: "00000002-0000-4000-8000-000000000002", Repo: "gamma-with-a-very-long-repository-name", LastPrompt: "日本語のプロンプトがここにありますよ 日本語のプロンプトがここにありますよ", LastActive: now.Add(-50 * time.Hour), Live: true, Pid: 42},
		{ID: "00000003-0000-4000-8000-000000000003", LastActive: now.Add(-100 * time.Hour)},
	}
}

// TestSessionPickerLabel_FitsAndDescribes pins #1105 problems 1 and 4: a row
// leads with something that tells sessions apart (name, else prompt) and is
// never wider than the terminal allows, so huh does not wrap it.
func TestSessionPickerLabel_FitsAndDescribes(t *testing.T) {
	sessions := pickerSessions()
	for _, width := range []int{40, 60, 80, 120, 0} {
		l := layoutPicker(sessions, width)
		limit := width - pickerChrome
		if width == 0 {
			limit = pickerDefaultWidth - pickerChrome
		}
		for _, s := range sessions {
			row := sessionPickerLabel(s, l)
			if w := ansi.StringWidth(row); w > limit {
				t.Errorf("width %d: row is %d cells, limit %d: %q", width, w, limit, row)
			}
			if !strings.Contains(row, "ago") {
				t.Errorf("width %d: row lost its age: %q", width, row)
			}
		}
	}

	l := layoutPicker(sessions, 100)
	first := sessionPickerLabel(sessions[0], l)
	if !strings.HasPrefix(first, "Fix the flaky retry logic") {
		t.Errorf("an unnamed session must lead with its prompt, got %q", first)
	}
	if strings.Contains(first, "00000000") {
		t.Errorf("the id must not lead the row: %q", first)
	}
	if got := sessionPickerLabel(sessions[1], l); !strings.HasPrefix(got, "release prep") {
		t.Errorf("a named session must lead with its name, got %q", got)
	}
	if got := sessionPickerLabel(sessions[3], l); !strings.HasPrefix(got, "00000003") {
		t.Errorf("a session with no name or prompt falls back to a short id, got %q", got)
	}
}

func TestLayoutPicker_DropsBranchThenRepo(t *testing.T) {
	sessions := []resume.Session{{ID: "x", Repo: "repository", Branch: "feature/abcdefg", LastPrompt: "p", LastActive: time.Now()}}
	wide := layoutPicker(sessions, 120)
	if wide.repo == 0 || wide.branch == 0 {
		t.Errorf("120 cols should hold every column, got %+v", wide)
	}
	mid := layoutPicker(sessions, 50)
	if mid.branch != 0 || mid.repo == 0 {
		t.Errorf("50 cols should drop the branch and keep the repo, got %+v", mid)
	}
	narrow := layoutPicker(sessions, 40)
	if narrow.repo != 0 || narrow.branch != 0 || narrow.title < 1 {
		t.Errorf("40 cols should keep only the title and age, got %+v", narrow)
	}
}

func TestLayoutPicker_ColumnsAlign(t *testing.T) {
	sessions := pickerSessions()
	l := layoutPicker(sessions, 120)
	want := -1
	for _, s := range sessions {
		left := strings.TrimSuffix(sessionPickerLabel(s, l), pickerAge(s))
		if want >= 0 && ansi.StringWidth(left) != want {
			t.Errorf("the age column moved between rows: %d vs %d", ansi.StringWidth(left), want)
		}
		want = ansi.StringWidth(left)
	}
}

// TestSessionPickerNote pins #1105 problem 3: a list cut at the limit says so.
func TestSessionPickerNote(t *testing.T) {
	if got := sessionPickerNote(25, 25, 1); !strings.Contains(got, "25") || !strings.Contains(got, "resume <text>") {
		t.Errorf("a list cut at its limit must say so and name the way to older ones, got %q", got)
	}
	if got := sessionPickerNote(25, 0, 1); got == "" {
		t.Error("limit 0 means the default of 25; a full list must still say so")
	}
	if got := sessionPickerNote(7, 25, 1); got != "" {
		t.Errorf("a list under its limit needs no note, got %q", got)
	}
	// Two filters cut at 25 each can show 40 rows; 40 is not how far back it goes.
	if got := sessionPickerNote(40, 25, 2); !strings.Contains(got, "25 newest per filter") || strings.Contains(got, "40") {
		t.Errorf("with several filters the note must give the per-filter limit, got %q", got)
	}
}

func typeKeys(m huh.Model, keys ...string) huh.Model {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "backspace":
			msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "space":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		case "ctrl+a":
			msg = tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}
		default:
			msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		m, _ = m.Update(msg)
	}
	return m
}

func newTestSessionSelect(note string, shown, width int) (huh.Model, *huh.MultiSelect[string]) {
	ss := sessionSelect{shown: shown, note: note, width: width}
	sel := huh.NewMultiSelect[string]().Title("Recent sessions").Description(ss.placeholderDescription()).
		Options(huh.NewOption("alpha one", "a"), huh.NewOption("beta two", "b")).
		WithKeyMap(sessionPickerKeys()).WithWidth(width).WithHeight(8).(*huh.MultiSelect[string])
	ss.MultiSelect = sel
	sel.Focus()
	return ss, sel
}

func view(m huh.Model) string { return ansi.Strip(m.View()) }

// TestSessionSelect_EmptyFilterSaysSo pins #1105 problem 5: a filter with no
// match shows a message instead of a column of blank rows, and the wrapper
// survives huh's Update round trip (huh stores whatever Update returns).
func TestSessionSelect_EmptyFilterSaysSo(t *testing.T) {
	m, _ := newTestSessionSelect("", 2, 60)

	m = typeKeys(m, "/", "z", "z")
	if _, ok := m.(sessionSelect); !ok {
		t.Fatalf("Update returned %T; the wrapper was dropped from the form", m)
	}
	if v := view(m); !strings.Contains(v, "No match.") {
		t.Errorf("an empty filter must say so, got:\n%s", v)
	}

	m = typeKeys(m, "backspace", "backspace", "a")
	if v := view(m); strings.Contains(v, "No match") || !strings.Contains(v, "alpha one") {
		t.Errorf("a matching filter must show its rows and no message, got:\n%s", v)
	}
}

// TestSessionSelect_EmptyFilterOfACutListNamesTheCut: when the list was cut,
// "no match" must not read as "no such session".
func TestSessionSelect_EmptyFilterOfACutListNamesTheCut(t *testing.T) {
	m, _ := newTestSessionSelect(sessionPickerNote(25, 25, 1), 25, 60)
	m = typeKeys(m, "/", "z")
	if v := view(m); !strings.Contains(v, "No match in the 25 listed.") {
		t.Errorf("got:\n%s", v)
	}
}

// TestSessionSelect_HeaderFollowsTheMode pins the hint wording: browsing says
// how to resume, filter and cancel; typing a filter says how to keep it and
// that Esc cancels the picker (it does not just clear the filter).
func TestSessionSelect_HeaderFollowsTheMode(t *testing.T) {
	note := sessionPickerNote(25, 25, 1)
	m, _ := newTestSessionSelect(note, 25, 80)

	v := view(m)
	if !strings.Contains(v, browseHint) || !strings.Contains(v, note) {
		t.Errorf("browsing must show the hint and the cut note, got:\n%s", v)
	}

	m = typeKeys(m, "/")
	v = view(m)
	if !strings.Contains(v, filterHint) || strings.Contains(v, browseHint) {
		t.Errorf("typing a filter must show the filter hint, got:\n%s", v)
	}
	if got := bindingHelp(m.(sessionSelect).KeyBinds()); got != "↑/↓ move • enter keep filter • esc cancel" {
		t.Errorf("the footer while typing a filter = %q", got)
	}
	if !strings.Contains(v, "searches the 25 listed only") {
		t.Errorf("typing a filter on a cut list must say what it searches, got:\n%s", v)
	}
	if strings.Contains(v, note) {
		t.Errorf("the cut note is noise while filtering, got:\n%s", v)
	}
}

// TestSessionSelect_HeaderNeverWraps: an injected line is cut to the terminal.
func TestSessionSelect_HeaderNeverWraps(t *testing.T) {
	m, _ := newTestSessionSelect(sessionPickerNote(25, 25, 1), 25, 40)
	for _, line := range strings.Split(view(m), "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Errorf("line is %d cells at width 40: %q", ansi.StringWidth(line), line)
		}
	}
}

// TestSessionSelect_NarrowHintKeepsTheWayOut: at 40 columns every hint must
// still end in how to leave, not be cut before it.
func TestSessionSelect_NarrowHintKeepsTheWayOut(t *testing.T) {
	m, _ := newTestSessionSelect("", 2, 40)
	for _, step := range [][]string{nil, {"space"}, {"down", "space"}} {
		m = typeKeys(m, step...)
		if hint := strings.Split(view(m), "\n")[1]; !strings.Contains(hint, "enter") || !strings.Contains(hint, "esc cancel") {
			t.Errorf("after %v the hint = %q", step, hint)
		}
	}
}

// TestKeymapCancel_FilterFooterNamesEnter pins the footer fix from #1105:
// Esc ends the form (Quit matches first), so the filter hint must not say
// `esc set filter`.
func TestKeymapCancel_FilterFooterNamesEnter(t *testing.T) {
	km := keymap.Cancel()
	if got := km.Select.SetFilter.Help().Key; got != "enter" {
		t.Errorf("Select set-filter hint = %q, want enter", got)
	}
	if got := km.MultiSelect.SetFilter.Help().Key; got != "enter" {
		t.Errorf("MultiSelect set-filter hint = %q, want enter", got)
	}
}

func bindingHelp(bs []key.Binding) string {
	parts := make([]string, 0, len(bs))
	for _, b := range bs {
		parts = append(parts, b.Help().Key+" "+b.Help().Desc)
	}
	return strings.Join(parts, " • ")
}

// TestSessionSelect_RendersInsideTheRealForm runs the wrapper through a full
// huh.Form with the app's own theme and keymap at a real terminal height. The
// View override edits huh's rendered lines by index, so this pins the layout
// against the real theme and against a huh bump: no placeholder line may
// survive, the header must sit under the title, and the form must fit its
// height.
func TestSessionSelect_RendersInsideTheRealForm(t *testing.T) {
	const cols, rows = 60, 14
	note := sessionPickerNote(25, 25, 1)
	ss := sessionSelect{shown: 25, note: note, width: cols}
	opts := make([]huh.Option[string], 25)
	for i := range opts {
		opts[i] = huh.NewOption(fmt.Sprintf("session %02d  repo  1h ago", i), fmt.Sprint(i))
	}
	ss.MultiSelect = huh.NewMultiSelect[string]().Title("Recent sessions").Description(ss.placeholderDescription()).
		Options(opts...)
	form := huh.NewForm(huh.NewGroup(ss)).WithKeyMap(sessionPickerKeys()).WithTheme(theme.Default().Huh()).
		WithWidth(cols).WithHeight(rows - 1)
	form.Init()
	m, _ := form.Update(tea.WindowSizeMsg{Width: cols, Height: rows})
	frame := ansi.Strip(m.(*huh.Form).View())
	lines := strings.Split(frame, "\n")

	if len(lines) > rows {
		t.Errorf("the form is %d lines, the terminal %d:\n%s", len(lines), rows, frame)
	}
	for _, l := range lines {
		if strings.TrimSpace(strings.Trim(l, "┃ ")) == "." {
			t.Errorf("a placeholder description line survived:\n%s", frame)
		}
	}
	want := []string{"Recent sessions", browseHint, note, "session 00"}
	at := 0
	for _, w := range want {
		found := false
		for ; at < len(lines); at++ {
			if strings.Contains(lines[at], w) {
				found = true
				at++
				break
			}
		}
		if !found {
			t.Errorf("%q missing or out of order in:\n%s", w, frame)
		}
	}
}

// pickIn drives the picker's own field with keys and returns what Enter means.
func pickIn(t *testing.T, sessions []resume.Session, keys ...string) (sessionSelect, []string) {
	t.Helper()
	ss := newSessionSelect(sessions, 100, "", nil)
	ss.WithKeyMap(sessionPickerKeys()).WithWidth(100).WithHeight(12)
	ss.Focus()
	got, ok := typeKeys(ss, keys...).(sessionSelect)
	if !ok {
		t.Fatal("the wrapper was dropped")
	}
	return got, got.chosen()
}

// TestSessionSelect_Chosen: Enter alone still means the row under the cursor
// (the picker's behaviour before it could select many), and toggled rows win.
func TestSessionSelect_Chosen(t *testing.T) {
	s := pickerSessions()
	for name, tc := range map[string]struct {
		keys []string
		want []string
	}{
		"nothing toggled":            {nil, []string{s[0].ID}},
		"cursor moved":               {[]string{"down"}, []string{s[1].ID}},
		"one toggled, cursor moved":  {[]string{"space", "down"}, []string{s[0].ID}},
		"two toggled":                {[]string{"down", "space", "down", "space"}, []string{s[1].ID, s[2].ID}},
		"toggled off again":          {[]string{"space", "space", "down"}, []string{s[1].ID}},
		"filtered, then plain enter": {[]string{"/", "b", "e", "t", "a", "enter"}, []string{s[1].ID}},
		"filter hides a toggled row": {[]string{"space", "/", "b", "e", "t", "a", "enter", "space"}, []string{s[0].ID, s[1].ID}},
		"space while filtering":      {[]string{"/", "f", "i", "x", "space", "enter"}, []string{s[0].ID}},
		"select-all is unbound":      {[]string{"ctrl+a", "down"}, []string{s[1].ID}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := pickIn(t, s, tc.keys...); !slices.Equal(got, tc.want) {
				t.Errorf("chosen = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSessionSelect_SameTextTogglesOne: huh toggles rows by their text, so two
// sessions that would read the same must not.
func TestSessionSelect_SameTextTogglesOne(t *testing.T) {
	now := time.Now()
	twins := []resume.Session{
		{ID: "11111111-0000-4000-8000-000000000000", Name: "review", Repo: "a", LastActive: now},
		{ID: "22222222-0000-4000-8000-000000000000", Name: "review", Repo: "a", LastActive: now},
	}
	ss, got := pickIn(t, twins, "space")
	if !slices.Equal(got, []string{twins[0].ID}) {
		t.Errorf("one toggle chose %v", got)
	}
	if v := view(ss); !strings.Contains(v, "11111111 review") || !strings.Contains(v, "22222222 review") {
		t.Errorf("twin rows must be told apart, got:\n%s", v)
	}
}

// TestSessionSelect_DownOnAnEmptyFilter: huh v2.0.3 puts the cursor on row -1
// here and panics when the filter matches again.
func TestSessionSelect_DownOnAnEmptyFilter(t *testing.T) {
	s := pickerSessions()
	ss, _ := pickIn(t, s, "/", "z", "z", "down", "backspace", "backspace")
	_ = ss.View()
	if got := ss.chosen(); !slices.Equal(got, []string{s[0].ID}) {
		t.Errorf("chosen = %v", got)
	}
}

// TestSessionSelect_HintFollowsTheSelection: once rows are toggled, Enter no
// longer means the row under the cursor.
func TestSessionSelect_HintFollowsTheSelection(t *testing.T) {
	s := pickerSessions()
	one, _ := pickIn(t, s, "space")
	if v := view(one); !strings.Contains(v, "resume the 1 selected") {
		t.Errorf("got:\n%s", v)
	}
	two, _ := pickIn(t, s, "space", "down", "space")
	if v := view(two); !strings.Contains(v, "open 2 in herdr-app tabs") {
		t.Errorf("got:\n%s", v)
	}
}

// TestSessionSelect_ShowsEveryRowThatFits: huh takes the header's lines out of
// a MultiSelect's own row count, so a short list showed one row and scrolled.
// A list taller than the terminal must still fit it.
func TestSessionSelect_ShowsEveryRowThatFits(t *testing.T) {
	many := make([]resume.Session, 25)
	for i := range many {
		many[i] = resume.Session{ID: fmt.Sprintf("%08d", i), Name: fmt.Sprintf("session %02d", i), LastActive: time.Now()}
	}
	for _, tc := range []struct{ sessions, rows, min int }{{2, 24, 2}, {4, 24, 4}, {4, 10, 4}, {25, 24, 15}, {25, 10, 3}} {
		for _, note := range []string{"", sessionPickerNote(25, 25, 1)} {
			ss := newSessionSelect(many[:tc.sessions], 80, note, nil)
			form := huh.NewForm(huh.NewGroup(ss)).WithKeyMap(sessionPickerKeys()).WithTheme(theme.Default().Huh()).WithHeight(tc.rows - 1)
			form.Init()
			m, _ := form.Update(tea.WindowSizeMsg{Width: 80, Height: tc.rows})
			frame := ansi.Strip(m.(*huh.Form).View())
			if got := strings.Count(frame, "session "); got < tc.min {
				t.Errorf("%d sessions in %d lines (note %q) shows %d, want at least %d:\n%s", tc.sessions, tc.rows, note, got, tc.min, frame)
			}
			if got := len(strings.Split(frame, "\n")); got > tc.rows {
				t.Errorf("%d sessions in %d lines: the form is %d lines", tc.sessions, tc.rows, got)
			}
		}
	}
}

// TestSessionSelect_NarrowTwinsToggleOne: at a width that cuts the title to
// nothing the ids do not fit either, and one Space must still toggle one row.
func TestSessionSelect_NarrowTwinsToggleOne(t *testing.T) {
	then := time.Now().Add(-3 * time.Hour)
	s := []resume.Session{
		{ID: "11111111-0000-4000-8000-000000000000", Name: "deploy fix", LastActive: then, Live: true},
		{ID: "22222222-0000-4000-8000-000000000000", Name: "api review", LastActive: then, Live: true},
	}
	for _, width := range []int{20, 24, 28, 30, 40} {
		var m huh.Model = newSessionSelect(s, width, "", nil)
		m.(sessionSelect).WithKeyMap(sessionPickerKeys()).WithWidth(width).WithHeight(8)
		if got := typeKeys(m, "space").(sessionSelect).chosen(); !slices.Equal(got, []string{s[0].ID}) {
			t.Errorf("width %d: one Space chose %v", width, got)
		}
	}
}
