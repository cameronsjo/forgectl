package tui

import (
	"context"
	"image/color"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/cameronsjo/forgectl/internal/theme"
)

// key builds a single-rune KEY PRESS. tea.KeyMsg is an interface in v2 that a
// release also satisfies, so tests construct the press explicitly — matching
// what the model switches on, and keeping a release from being mistaken for a
// second press.
//
// Single-rune only, enforced rather than assumed. A named or modified key
// ("esc", "ctrl+c") does not round-trip through this shape: Code would take the
// first letter while Text carried the whole name, producing a message that
// matches the model's switch for the wrong reason — or not at all — and a test
// that passes or fails on an accident. Build those with an explicit
// tea.KeyPressMsg{Code: tea.KeyEscape} instead, as TestHub_EscQuits does.
func key(s string) tea.KeyPressMsg {
	r := []rune(s)
	if len(r) != 1 {
		panic("tui test: key() takes exactly one rune, got " + strconv.Quote(s) + "; use tea.KeyPressMsg directly for named or modified keys")
	}
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

func sized(m model, w, h int) model {
	out, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return out.(model)
}

// TestBackgroundColorMsgRepaintsStyles pins the Init probe's one consumer:
// receiving a BackgroundColorMsg must actually flip the rendered palette, not
// just record the bit. theme.Artificer's accent hex differs between dark
// (#dbbb6f) and light (#7a5a10) modes, so the header render below carries the
// difference directly — this would stay green even if WithDark's return value
// were silently dropped instead of reassigned onto m.theme/m.styles.
func TestBackgroundColorMsgRepaintsStyles(t *testing.T) {
	m := sized(newModel(context.Background(), RunOptions{Hub: frameHub(), NoIcons: true, Theme: theme.Default()}), 80, 24)
	before := m.View().Content

	out, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
	m = out.(model)

	if m.theme.IsDark() {
		t.Fatal("expected WithDark(false) after a light BackgroundColorMsg")
	}
	after := m.View().Content
	if before == after {
		t.Error("BackgroundColorMsg did not change the rendered view; styles were not rebuilt")
	}
}

// hubTestModel starts a model in hubMode with two entries: a leafless
// module ("doctor") and one with a NeedsArgs leaf ("pr").
func hubTestModel() model {
	hub := []HubEntry{
		{Name: "audit", Short: "check every clone", Core: true, Key: 1},
		{Name: "doctor", Short: "health check", Core: false, Key: 2},
		{Name: "pr", Short: "review a PR", Core: true, Key: 3, Leaves: []HubLeaf{
			{Name: "pr", Short: "review a PR", Use: "pr <ref>", NeedsArgs: true, Self: true},
			{Name: "list", Short: "list sessions", Use: "list"},
		}},
	}
	return sized(newModel(context.Background(), RunOptions{Hub: hub, Theme: theme.Default()}), 80, 24)
}

func TestHub_StartsInHubMode(t *testing.T) {
	m := hubTestModel()
	if m.mode != hubMode {
		t.Fatalf("expected hubMode by default, got %v", m.mode)
	}
}

func TestHub_EscQuits(t *testing.T) {
	m := hubTestModel()
	out, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = out.(model)
	if m.mode != hubMode {
		t.Errorf("esc from hubMode should stay in hubMode (quit is the cmd, not a mode change), got %v", m.mode)
	}
	if cmd == nil {
		t.Error("esc from hubMode should return tea.Quit, got nil cmd")
	}
}

// TestHub_LeaflessEntryRunsDirectly pins doctor's leafless-row behavior:
// selecting it quits with an ActionRunVerb for its own name.
func TestHub_LeaflessEntryRunsDirectly(t *testing.T) {
	m := hubTestModel() // doctor is index 1
	out, cmd := m.Update(key("2"))
	m = out.(model)
	if m.action.Kind != ActionRunVerb {
		t.Fatalf("expected ActionRunVerb, got %+v", m.action)
	}
	if len(m.action.Argv) != 1 || m.action.Argv[0] != "doctor" {
		t.Errorf("Argv = %v, want [doctor]", m.action.Argv)
	}
	if cmd == nil {
		t.Error("selecting a leafless entry should quit")
	}
}

// TestHub_NeedsArgsLeafOpensPickerWithoutRunning pins the pr <ref> contract
// (forgectl#730 item 4): selecting a leaf that needs one argument opens the
// picker in place and runs nothing until a value is chosen.
func TestHub_NeedsArgsLeafOpensPickerWithoutRunning(t *testing.T) {
	m := hubTestModel()
	out, _ := m.Update(key("3")) // pr row -> leavesMode
	m = out.(model)
	if m.mode != leavesMode {
		t.Fatalf("expected leavesMode, got %v", m.mode)
	}
	out, cmd := choose(m, "1") // pr's own NeedsArgs leaf
	m = out.(model)
	if m.picker == nil {
		t.Fatal("expected the argument picker to open")
	}
	if m.action.Kind != ActionNone || cmd != nil {
		t.Errorf("opening the picker ran something: %+v", m.action)
	}
	if got := strings.Join(m.picker.prefix, " "); got != "pr" || m.picker.placeholder != "<ref>" {
		t.Errorf("picker prefix/placeholder = %q/%q, want pr/<ref>", got, m.picker.placeholder)
	}
}

// TestHub_LeafRunsWithFullArgv pins the complete-argv case: selecting
// "list" under pr's leaves quits with ActionRunVerb{Argv: [pr list]}.
func TestHub_LeafRunsWithFullArgv(t *testing.T) {
	m := hubTestModel()
	out, _ := m.Update(key("3")) // pr row -> leavesMode
	m = out.(model)
	out, _ = choose(m, "2") // pr's "list" leaf
	m = out.(model)
	if m.action.Kind != ActionRunVerb {
		t.Fatalf("expected ActionRunVerb, got %+v", m.action)
	}
	if strings.Join(m.action.Argv, " ") != "pr list" {
		t.Errorf("Argv = %v, want [pr list]", m.action.Argv)
	}
}

// TestLeavesEscReturnsToHub pins leavesMode's esc target: back to the hub.
func TestLeavesEscReturnsToHub(t *testing.T) {
	m := hubTestModel()
	out, _ := m.Update(key("3")) // pr row -> leavesMode
	m = out.(model)
	out, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = out.(model)
	if m.mode != hubMode {
		t.Errorf("esc from leavesMode should return to hubMode, got %v", m.mode)
	}
	if cmd != nil {
		t.Error("esc from leavesMode should not quit")
	}
}

// nestedHubModel is hubTestModel's pr with a nested group, reviewed, whose
// own leaves are one runnable verb and one that needs an argument (#916).
func nestedHubModel() model {
	hub := []HubEntry{
		{Name: "pr", Short: "review a PR", Core: true, Key: 1, Leaves: []HubLeaf{
			{Name: "pr", Short: "review a PR", Use: "pr <ref>", NeedsArgs: true, Self: true},
			{Name: "list", Short: "list sessions", Use: "list"},
			{Name: "reviewed", Short: "manage marks", Use: "reviewed", Leaves: []HubLeaf{
				{Name: "mark", Short: "mark a PR", Use: "mark <ref>", NeedsArgs: true},
				{Name: "sync", Short: "prune marks", Use: "sync"},
			}},
		}},
	}
	return sized(newModel(context.Background(), RunOptions{Hub: hub, Theme: theme.Default()}), 80, 24)
}

// TestHub_NestedGroupOpensItsLeaves pins #916: selecting a group leaf opens
// its subcommands instead of running the group, and a verb inside it runs
// with the whole path as argv.
func TestHub_NestedGroupOpensItsLeaves(t *testing.T) {
	m := nestedHubModel()
	out, _ := m.Update(key("1")) // pr row -> leavesMode
	m = out.(model)
	out, cmd := choose(m, "3") // the reviewed group
	m = out.(model)
	if m.action.Kind != ActionNone || cmd != nil {
		t.Fatalf("selecting a group ran something: %+v", m.action)
	}
	if m.mode != leavesMode || strings.Join(m.leavesPath, " ") != "pr reviewed" {
		t.Fatalf("group did not open: mode=%v path=%q", m.mode, m.leavesPath)
	}
	if got := m.selectedDollar(); !strings.Contains(got, "pr reviewed mark <ref>") {
		t.Errorf("dollar line = %q, want the nested usage", got)
	}
	out, cmd = choose(m, "2") // sync
	m = out.(model)
	if m.action.Kind != ActionRunVerb || strings.Join(m.action.Argv, " ") != "pr reviewed sync" || cmd == nil {
		t.Errorf("nested verb = %+v, want ActionRunVerb [pr reviewed sync]", m.action)
	}
}

// TestHub_NestedNeedsArgsLeafOpensPicker pins the picker prefix for an
// argument-taking verb inside a nested group.
func TestHub_NestedNeedsArgsLeafOpensPicker(t *testing.T) {
	m := nestedHubModel()
	out, _ := m.Update(key("1"))
	m = out.(model)
	out, _ = choose(m, "3")
	m = out.(model)
	out, cmd := choose(m, "1") // mark <ref>
	m = out.(model)
	if m.picker == nil || cmd != nil {
		t.Fatalf("mark did not open the picker: picker=%v action=%+v", m.picker != nil, m.action)
	}
	if got := strings.Join(m.picker.prefix, " "); got != "pr reviewed mark" || m.picker.placeholder != "<ref>" {
		t.Errorf("picker prefix/placeholder = %q/%q, want pr reviewed mark/<ref>", got, m.picker.placeholder)
	}
}

// TestHub_NestedGroupEscClimbsOneLevel pins esc inside a nested group: back
// to the list it was opened from with the group still selected, then to the
// hub.
func TestHub_NestedGroupEscClimbsOneLevel(t *testing.T) {
	m := nestedHubModel()
	out, _ := m.Update(key("1"))
	m = out.(model)
	out, _ = choose(m, "3")
	m = out.(model)
	out, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = out.(model)
	if cmd != nil || m.mode != leavesMode || strings.Join(m.leavesPath, " ") != "pr" {
		t.Fatalf("esc from a nested group: mode=%v path=%q quit=%v", m.mode, m.leavesPath, cmd != nil)
	}
	if it, ok := m.l.SelectedItem().(leafItem); !ok || it.leaf.Name != "reviewed" {
		t.Errorf("cursor after esc = %+v, want the reviewed row", m.l.SelectedItem())
	}
	if got := m.selectedDollar(); !strings.Contains(got, "pr reviewed <subcommand>") {
		t.Errorf("dollar line on a group row = %q, want pr reviewed <subcommand>", got)
	}
	out, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = out.(model)
	if m.mode != hubMode {
		t.Errorf("second esc: mode=%v, want hubMode", m.mode)
	}
}

// TestHub_ChildNamedLikeItsParent pins #948: the synthetic self leaf is told
// apart from a real subcommand by its Self flag, not by name. Under pr, the
// self leaf runs `pr <ref>` while a real child group also named "pr" opens,
// and its own verb runs as pr pr run; esc climbs back onto that group's row,
// not onto the self leaf that shares its name.
func TestHub_ChildNamedLikeItsParent(t *testing.T) {
	self := HubLeaf{Name: "pr", Use: "pr <ref>", NeedsArgs: true, Self: true}
	child := HubLeaf{Name: "pr", Use: "pr", Leaves: []HubLeaf{{Name: "run", Use: "run"}}}
	if got := strings.Join(leafArgv([]string{"pr"}, self), " "); got != "pr" {
		t.Errorf("leafArgv(self) = %q, want pr", got)
	}
	if got := strings.Join(leafArgv([]string{"pr"}, child), " "); got != "pr pr" {
		t.Errorf("leafArgv(child named pr) = %q, want pr pr", got)
	}

	hub := []HubEntry{{Name: "pr", Short: "review a PR", Core: true, Key: 1, Leaves: []HubLeaf{self, child}}}
	m := sized(newModel(context.Background(), RunOptions{Hub: hub, Theme: theme.Default()}), 80, 24)
	out, _ := m.Update(key("1"))
	m = out.(model)
	out, _ = choose(m, "2") // the child group named pr
	m = out.(model)
	if strings.Join(m.leavesPath, " ") != "pr pr" {
		t.Fatalf("child group did not open: path=%q", m.leavesPath)
	}
	out, _ = choose(m, "1") // run
	m = out.(model)
	if m.action.Kind != ActionRunVerb || strings.Join(m.action.Argv, " ") != "pr pr run" {
		t.Errorf("nested verb = %+v, want ActionRunVerb [pr pr run]", m.action)
	}

	m = sized(newModel(context.Background(), RunOptions{Hub: hub, Theme: theme.Default()}), 80, 24)
	out, _ = m.Update(key("1"))
	m = out.(model)
	out, _ = choose(m, "2")
	m = out.(model)
	out, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = out.(model)
	if it, ok := m.l.SelectedItem().(leafItem); !ok || it.leaf.Self || len(it.leaf.Leaves) == 0 {
		t.Errorf("cursor after esc = %+v, want the child group's row", m.l.SelectedItem())
	}
}

// choose picks a row in one of the hub's deeper lists the way a user does: a
// digit moves the cursor there, and enter acts on it.
func choose(m model, digit string) (tea.Model, tea.Cmd) {
	out, _ := m.Update(key(digit))
	return out.(model).Update(tea.KeyPressMsg{Code: tea.KeyEnter})
}
