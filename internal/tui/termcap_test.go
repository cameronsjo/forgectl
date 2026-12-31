package tui

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/theme"
)

// TestTUITextIsCapped is #934 for the TUI: an error draws text forgectl did not
// compose, so it is escaped AND bounded. One 100k-rune value cannot flood the
// screen, and a cut value keeps its head.
//
// Mutation that turns it red: print errStatus's text through termsafe.SafeLine
// instead of the capped form.
func TestTUITextIsCapped(t *testing.T) {
	got := errStatus("", errors.New("ERR"+strings.Repeat("x\u202e", 50_000)), theme.Default().Styles())
	if n := utf8.RuneCountInString(got); n > statusMaxRunes+256 {
		t.Errorf("rendered %d runes; want it capped near %d", n, statusMaxRunes)
	}
	if !strings.Contains(got, "ERR") {
		t.Errorf("rendered %.120q; want its head kept", got)
	}
}

func TestDumbTerminal(t *testing.T) {
	for term, want := range map[string]bool{"dumb": true, "": false, "xterm-256color": false, "linux": false} {
		if got := DumbTerminal(term); got != want {
			t.Errorf("DumbTerminal(%q) = %v, want %v", term, got, want)
		}
	}
	err := DumbTerminalError("desk: the dashboard", "desk --frame")
	if !errors.Is(err, ErrDumbTerminal) || err.Error() != "desk: the dashboard: TERM=dumb cannot draw a full-screen view; use desk --frame" {
		t.Errorf("DumbTerminalError = %v", err)
	}
}
