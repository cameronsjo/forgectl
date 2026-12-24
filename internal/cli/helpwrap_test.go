package cli

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
)

// rootHelpAt renders root help as a terminal cols wide would get it.
func rootHelpAt(t *testing.T, cols int) string {
	t.Helper()
	old := helpTerminalWidth
	helpTerminalWidth = func(io.Writer) int { return cols }
	t.Cleanup(func() { helpTerminalWidth = old })
	return rootHelpPage(t, newRoot(module.Deps{Runner: &exec.FakeRunner{}}), "--help")
}

// TestRootHelpWrapsToTheTerminal pins forgectl#1151: at 80 columns no line of
// root help runs past the edge, a wrapped description continues in its own
// column, and no word is lost.
func TestRootHelpWrapsToTheTerminal(t *testing.T) {
	whole := rootHelpAt(t, 0)
	page := rootHelpAt(t, 80)
	col := 0
	for line := range strings.Lines(page) {
		if i := strings.Index(line, "Clean-Room review"); i > 0 {
			col = i
		}
	}
	if col == 0 {
		t.Fatalf("root help has no pr row:\n%s", page)
	}
	wrapped := false
	inRows := false
	for line := range strings.Lines(page) {
		line = strings.TrimSuffix(line, "\n")
		inRows = inRows || strings.TrimSpace(line) == "COMMANDS"
		if !inRows {
			continue // the prose above is fang's own wrap, to the real stdout
		}
		if w := ansi.StringWidth(line); w > 80 {
			t.Errorf("line is %d columns: %q", w, line)
		}
		if indent := len(line) - len(strings.TrimLeft(line, " ")); line != "" && indent > helpRowIndent {
			wrapped = true
			if indent != col {
				t.Errorf("continuation starts at column %d, want %d: %q", indent, col, line)
			}
		}
	}
	if !wrapped {
		t.Error("nothing wrapped at 80 columns; the test proves nothing")
	}
	if a, b := strings.Join(strings.Fields(whole), " "), strings.Join(strings.Fields(page), " "); a != b {
		t.Errorf("wrapping changed the words:\n got %s\nwant %s", b, a)
	}
	if narrow := rootHelpAt(t, 40); narrow != whole {
		t.Error("at 40 columns there is no room to wrap, so rows should print whole")
	}
}

// TestRootHelpWrapKeepsWordsWhole sweeps the widths that wrap: a break inside
// a hyphenated word or a flag name ("--" / "install") would change the words.
func TestRootHelpWrapKeepsWordsWhole(t *testing.T) {
	want := strings.Fields(rootHelpAt(t, 0))
	for cols := 54; cols < 120; cols++ {
		if got := strings.Fields(rootHelpAt(t, cols)); !slices.Equal(got, want) {
			t.Errorf("at %d columns wrapping split a word", cols)
		}
	}
}

func TestWrapHelpRowKeepsColor(t *testing.T) {
	row := "    \x1b[31mkey\x1b[m  \x1b[32mone two three four five six seven\x1b[m"
	got := wrapHelpRow(row, 32)
	for line := range strings.SplitSeq(got, "\n") {
		if w := ansi.StringWidth(line); w > 32 {
			t.Errorf("line is %d columns: %q", w, line)
		}
	}
	if want := "    key  one two three four five\n         six seven"; ansi.Strip(got) != want {
		t.Errorf("wrapped = %q, want %q", ansi.Strip(got), want)
	}
	if !strings.Contains(got, "\x1b[31mkey") || !strings.Contains(got, "\x1b[32m") {
		t.Errorf("wrapping lost a color: %q", got)
	}
	for _, same := range []string{"  prose " + strings.Repeat("word ", 20), "    " + strings.Repeat("x", 90)} {
		if got := wrapHelpRow(same, 32); got != same {
			t.Errorf("wrapHelpRow(%q) = %q, want it unchanged", same, got)
		}
	}
}

func TestRowWrapWriterSplitWrites(t *testing.T) {
	var out strings.Builder
	w := &rowWrapWriter{w: &out, width: 32}
	for _, b := range []byte("    key  one two three four five six\nno newline") {
		if n, err := w.Write([]byte{b}); n != 1 || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}
	if want := "    key  one two three four five\n         six\nno newline"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}
