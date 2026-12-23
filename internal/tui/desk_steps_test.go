// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func stepsText(steps string, width int) string {
	return ansi.Strip(strings.Join(stepsLines(theme.Default().Styles(), steps, width), "\n"))
}

// desk ui drops the markdown marks a reader does not need and nothing that
// could be part of a command or an address (#1490).
func TestStepsLines_DropsMarksKeepsCommands(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"bold", "2. Create a token with **publish** scope only.", "2. Create a token with publish scope only."},
		{"code keeps its backticks", "Paste it into `NPM_TOKEN`.", "Paste it into `NPM_TOKEN`."},
		{"stars in code", "Run `rm **/*.o **/*.a` now", "Run `rm **/*.o **/*.a` now"},
		{"stars in a bare glob", "rm **/*.o **/*.a", "rm **/*.o **/*.a"},
		{"underscores", "set __init__ and MY_VAR_X", "set __init__ and MY_VAR_X"},
		{"heading", "## Before you start", "Before you start"},
		{"not a heading", "#1490 is open", "#1490 is open"},
		{"bullet", "- one\n  * two", "• one\n  • two"},
		{"flag is no bullet", "--force stays", "--force stays"},
		{"link shows its address", "[the portal](https://evil.example/x)", "the portal (https://evil.example/x)"},
		{"fence", "```sh\n# **not** a heading\n- x\n```\nafter **it**", "# **not** a heading\n- x\nafter it"},
		{"open fence", "```\n**a**", "**a**"},
		{"blank line", "a\n\nb", "a\n\nb"},
	} {
		if got := stepsText(c.in, 80); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStepsLines_WrapsAndStaysInert(t *testing.T) {
	h := termsafetest.Hostile
	in := "# " + h("head") + "\n- **" + h("bold") + "** and `" + h("code") + "` [" + h("l") + "](https://a.example)\n" +
		strings.Repeat("**word** ", 40) + "\n" + strings.Repeat("x", 90)
	for _, w := range []int{20, 40, 66} {
		lines := stepsLines(theme.Default().Styles(), in, w)
		for _, l := range lines {
			if got := ansi.StringWidth(l); got > w {
				t.Errorf("width %d: line is %d wide: %q", w, got, ansi.Strip(l))
			}
		}
		termsafetest.AssertInert(t, "steps", strings.Join(lines, "\n"))
	}
}

// The footer offers only what the selected row takes, a title uses the row's
// whole width, and a script is named as the dashboard names it (#1490).
func TestDeskAskFooterTitleAndName(t *testing.T) {
	title := "Sign in to the package registry on the build host"
	s := deskAskFixture(ask.Ask{Title: title, Allow: []ask.Kind{ask.KindReply}})
	m := newDeskAskTestModel(t, s, []DeskAskScript{{Name: "01-merge-1201", State: "waiting", What: "Merge", SHA256: strings.Repeat("ab", 32)}})
	m.width, m.height = 66, 30
	screen := func() string { return ansi.Strip(m.View().Content) }
	last := func() string { l := strings.Split(strings.TrimRight(screen(), "\n "), "\n"); return l[len(l)-1] }
	if f := last(); !strings.Contains(f, "r reply") || strings.Contains(f, "d done") || strings.Contains(f, "l link") || !strings.Contains(f, "q quit") {
		t.Errorf("footer for a reply-only ask: %q", f)
	}
	if out := screen(); !strings.Contains(out, "▸ "+title+"  1h") {
		t.Errorf("the title is cut though the row has room:\n%s", out)
	}
	m.move(1)
	if f := last(); strings.Contains(f, "r reply") || strings.Contains(f, "s snooze") || !strings.Contains(f, "↑/↓ select") {
		t.Errorf("footer for a script: %q", f)
	}
	if out := screen(); !strings.Contains(out, "▸ 01 merge-1201  Merge") || strings.Contains(out, "01-merge-1201") {
		t.Errorf("the script is not named as the dashboard names it:\n%s", out)
	}
}
