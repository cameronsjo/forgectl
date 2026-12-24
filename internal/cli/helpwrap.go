package cli

import (
	"bytes"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

// helpWrapMinRoom is the narrowest description column worth wrapping into.
// Below it a row is printed whole and the terminal breaks it.
const helpWrapMinRoom = 20

// helpRowIndent is how far fang indents a command or flag row.
const helpRowIndent = 4

// helpTerminalWidth is a writer's width in columns, 0 when it is not a
// terminal. It is a seam so a test can pin a width without a pty.
var helpTerminalWidth = writerWidth

// rowWrapWriter wraps the command and flag rows of a fang help page to width,
// starting each further line in the description column (forgectl#1151). fang
// prints a row on one line however narrow the terminal is, and it folds any
// newline in a command's Short, so the rows can only be wrapped once rendered.
type rowWrapWriter struct {
	w     io.Writer
	width int
	buf   []byte
}

func (r *rowWrapWriter) Write(p []byte) (int, error) {
	r.buf = append(r.buf, p...)
	i := bytes.LastIndexByte(r.buf, '\n')
	if i < 0 {
		return len(p), nil
	}
	var out strings.Builder
	for line := range strings.Lines(string(r.buf[:i+1])) {
		out.WriteString(wrapHelpRow(strings.TrimSuffix(line, "\n"), r.width))
		out.WriteByte('\n')
	}
	r.buf = append(r.buf[:0], r.buf[i+1:]...)
	if _, err := io.WriteString(r.w, out.String()); err != nil {
		return 0, err //nolint:wrapcheck // a writer must return the sink's error as is
	}
	return len(p), nil
}

// flush writes a last line that had no newline.
func (r *rowWrapWriter) flush() error {
	if len(r.buf) == 0 {
		return nil
	}
	_, err := io.WriteString(r.w, wrapHelpRow(string(r.buf), r.width))
	r.buf = r.buf[:0]
	return err //nolint:wrapcheck // a writer must return the sink's error as is
}

// wrapHelpRow wraps one rendered line. Anything that fits, or is not a row (an
// indented key, two or more spaces, a description), comes back unchanged.
func wrapHelpRow(line string, width int) string {
	if ansi.StringWidth(line) <= width {
		return line
	}
	plain := ansi.Strip(line)
	key := strings.TrimLeft(plain, " ")
	if len(plain)-len(key) != helpRowIndent {
		return line
	}
	gap := strings.Index(key, "  ")
	if gap < 0 {
		return line
	}
	desc := strings.TrimLeft(key[gap:], " ")
	col := ansi.StringWidth(plain) - ansi.StringWidth(desc)
	if desc == "" || width-col < helpWrapMinRoom {
		return line
	}
	// ansi.Wrap also breaks after a hyphen, which would split "--install" and
	// "dry-run", so hyphens go through it as non-breaking ones.
	body := strings.ReplaceAll(ansi.TruncateLeft(line, col, ""), "-", "\u2011")
	body = strings.ReplaceAll(ansi.Wrap(body, width-col, ""), "\u2011", "-")
	return ansi.Truncate(line, col, "") + strings.ReplaceAll(body, "\n", "\n"+strings.Repeat(" ", col))
}

// wrapFile is a terminal whose writes go through a rowWrapWriter. It stays a
// term.File, so fang still detects the terminal's colors through it.
type wrapFile struct {
	term.File
	rows *rowWrapWriter
}

func (f wrapFile) Write(p []byte) (int, error) { return f.rows.Write(p) }

// withWrappedRows runs fn with c's stdout wrapping help rows to the terminal's
// width, then flushes and restores it. Off a terminal it only runs fn.
func withWrappedRows(c *cobra.Command, fn func()) {
	out := c.OutOrStdout()
	width := helpTerminalWidth(out)
	if width == 0 {
		fn()
		return
	}
	rows := &rowWrapWriter{w: out, width: width}
	if f, isFile := out.(term.File); isFile {
		c.SetOut(wrapFile{File: f, rows: rows})
	} else {
		c.SetOut(rows)
	}
	defer func() {
		_ = rows.flush()
		restoreOut(c, out)
	}()
	fn()
}
