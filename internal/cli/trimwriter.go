package cli

import (
	"io"
	"os"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// isTerminalFd is a seam so a test can pin either answer without a pty.
var isTerminalFd = term.IsTerminal

// trimIfNotTerminal returns w wrapped in a termsafe.TrailingTrimWriter, or w
// itself and a nil writer when w is a terminal (forgectl#1086). A writer that
// is not a file (a buffer, a pipe wrapper) counts as not a terminal.
func trimIfNotTerminal(w io.Writer) (io.Writer, *termsafe.TrailingTrimWriter) {
	if f, ok := w.(term.File); ok && isTerminalFd(f.Fd()) {
		return w, nil
	}
	t := termsafe.NewTrailingTrimWriter(w)
	return t, t
}

// trimHelpFrames makes every help page a command renders strip its padding off
// a terminal. fang installs its help function on the root alone, so each other
// command gets a wrapper that calls it with that command's stream swapped for
// a trimming one for the length of the call. The stream is the command's own,
// so a command's data output never passes through the trim, and each stream is
// judged on its own. The root's page is covered in execCommand.
//
// It replaces any help function a subcommand set for itself, because cobra
// exposes no way to tell one from an inherited one. TestNoCommandSetsItsOwnHelpFunc
// fails if one appears, so that is a decision to make then.
func trimHelpFrames(root *cobra.Command) {
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			sub.SetHelpFunc(func(c *cobra.Command, args []string) {
				// The root's function is fang's, installed once Execute runs.
				withTrimmedOut(c, func() { c.Root().HelpFunc()(c, args) })
			})
			walk(sub)
		}
	}
	walk(root)
}

// withTrimmedOut runs fn with c's stdout replaced by a trimming writer when
// stdout is not a terminal, then flushes and restores it.
func withTrimmedOut(c *cobra.Command, fn func()) {
	out := c.OutOrStdout()
	trimmed, t := trimIfNotTerminal(out)
	if t == nil {
		fn()
		return
	}
	c.SetOut(trimmed)
	defer func() {
		_ = t.Flush()
		restoreOut(c, out)
	}()
	fn()
}

// restoreOut puts back the stdout c had before withTrimmedOut. cobra has no
// getter for a command's own writer, so a command whose stream matches what it
// would inherit goes back to inheriting (SetOut(nil)); pinning it to the old
// writer would hide a later change to its parent's.
func restoreOut(c *cobra.Command, out io.Writer) {
	var inherited io.Writer = os.Stdout
	if p := c.Parent(); p != nil {
		inherited = p.OutOrStdout()
	}
	if out == inherited {
		c.SetOut(nil)
		return
	}
	c.SetOut(out)
}

// trimErrorFrame makes a fang error frame strip its padding when it is
// written to a stream that is not a terminal, by the same test the help frames
// use. fang hands the handler a colorprofile.Writer; the trim goes below it,
// on the real stream, so it sees the text after the color codes are stripped.
// The returned func flushes and must run after the frame is rendered.
func trimErrorFrame(w io.Writer) (done func()) {
	cw, ok := w.(*colorprofile.Writer)
	if !ok {
		return func() {}
	}
	trimmed, t := trimIfNotTerminal(cw.Forward)
	if t == nil {
		return func() {}
	}
	cw.Forward = trimmed
	return func() { _ = t.Flush() }
}
