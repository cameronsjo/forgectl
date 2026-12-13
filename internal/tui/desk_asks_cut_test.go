// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// CAM-1140: desk ui never clips a line silently. A cut line ends in "…", a
// sha256 wraps whole, and the snooze prompt keeps every choice on screen.

const deskAskCutSHA = "0123456789abcdef1123456789abcdef2123456789abcdef3123456789abcdef"

// deskAskCutFrame draws one frame of a view holding one long-titled ask and
// one script, at width x 40, with the cursor on row.
func deskAskCutFrame(t *testing.T, width int, row string, snooze bool) []string {
	t.Helper()
	s := deskAskFixture(ask.Ask{Title: "rotate the staging signing key " + strings.Repeat("and then confirm the rollout ", 8)})
	m := newDeskAsksModel(context.Background(), DeskAsksOptions{
		Store: s, Theme: theme.Default(), Now: func() time.Time { return s.now },
		Scripts: func() ([]DeskAskScript, error) {
			return []DeskAskScript{{Name: "01-merge", State: "waiting", What: "merge the release branch", SHA256: deskAskCutSHA}}, nil
		},
	})
	if err := m.readLog(); err != nil {
		t.Fatal(err)
	}
	m.loadScripts()
	m.width, m.height = width, 40
	for i, r := range m.rows {
		if rowKey(r) == row {
			m.cursor = i
		}
	}
	if snooze {
		m = deskAskPress(t, m, key("s"))
		if m.mode != deskAsksSnooze {
			t.Fatalf("s opens the snooze prompt, mode %v", m.mode)
		}
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > width {
			t.Fatalf("line wider than %d (%d): %q", width, w, l)
		}
	}
	return lines
}

func TestDeskAskHashWrapsWhole(t *testing.T) {
	for _, width := range []int{66, 120} {
		lines := deskAskCutFrame(t, width, "script:01-merge", false)
		var hex string
		for i, l := range lines {
			if _, after, ok := strings.Cut(l, "sha256 "); ok {
				hex = strings.TrimSpace(after)
				for _, next := range lines[i+1:] {
					// Continuation lines hold only the next chunk, under the first.
					_, right, _ := strings.Cut(next, "│ ")
					if strings.Contains(next, "│ ") {
						next = right
					}
					chunk := strings.TrimSpace(next)
					if chunk == "" || strings.Trim(chunk, "0123456789abcdef") != "" {
						break
					}
					hex += chunk
				}
				break
			}
		}
		if hex != deskAskCutSHA {
			t.Errorf("width %d: hash read back %q, want the whole %q\n%s", width, hex, deskAskCutSHA, strings.Join(lines, "\n"))
		}
		if strings.Contains(strings.Join(lines, "\n"), deskAskCutSHA[:40]+"…") {
			t.Errorf("width %d: hash is cut", width)
		}
	}
}

func TestDeskAskSnoozePromptListsEveryChoice(t *testing.T) {
	for _, width := range []int{66, 120} {
		frame := strings.Join(deskAskCutFrame(t, width, "ask:ask-00000000", true), "\n")
		for _, choice := range []string{"1 one hour", "2 four hours", "3 until 9:00 tomorrow", "4 one week"} {
			if !strings.Contains(frame, choice) {
				t.Errorf("width %d: snooze prompt lacks %q\n%s", width, choice, frame)
			}
		}
	}
}

func TestDeskAskLongTitleEndsWithMarker(t *testing.T) {
	for _, width := range []int{66, 120} {
		lines := deskAskCutFrame(t, width, "ask:ask-00000000", false)
		var row string
		for _, l := range lines {
			if strings.Contains(l, "▸ rotate the staging signing key") {
				row = l
				break
			}
		}
		if row == "" {
			t.Fatalf("width %d: no row for the long title\n%s", width, strings.Join(lines, "\n"))
		}
		left, _, _ := strings.Cut(row, " │ ")
		if !strings.Contains(left, "…") {
			t.Errorf("width %d: long title row %q does not end its cut with …", width, row)
		}
	}
}

// TestDeskAskEveryCutLineEndsWithMarker draws a header too long for the
// window and checks that the line that lost its end says so.
func TestDeskAskEveryCutLineEndsWithMarker(t *testing.T) {
	got := fitWidth([]string{strings.Repeat("x", 80), "short"}, 66)
	if ansi.StringWidth(got[0]) != 66 || !strings.HasSuffix(got[0], "…") {
		t.Fatalf("cut line = %q, want 66 cells ending in …", got[0])
	}
	if got[1] != "short" {
		t.Fatalf("a line that fits is unchanged, got %q", got[1])
	}
}
