package fangsafe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/theme"
)

func TestProbeUnsafeFor(t *testing.T) {
	tty := func(term string) theme.Env { return theme.Env{StdinTTY: true, StdoutTTY: true, Term: term} }
	cases := []struct {
		name      string
		stdoutTTY bool
		env       theme.Env
		want      bool
	}{
		{"probe allowed", true, tty("xterm-256color"), false},
		{"tmux", true, tty("tmux-256color"), true},
		{"TERM=dumb", true, tty("dumb"), true},
		{"NO_COLOR", true, theme.Env{StdinTTY: true, StdoutTTY: true, Term: "xterm", NoColor: true}, true},
		{"stdout not a tty", false, tty("dumb"), false},
		{"stdin not a tty", true, theme.Env{StdoutTTY: true, Term: "dumb"}, false},
	}
	for _, c := range cases {
		if got := ProbeUnsafeFor(c.stdoutTTY, theme.ModeAuto, c.env); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWithoutTerminalStdin_SwapsAndRestores(t *testing.T) {
	prev := os.Stdin
	var during *os.File
	WithoutTerminalStdin(func() { during = os.Stdin })
	if during == prev {
		t.Fatal("os.Stdin was not swapped during fn")
	}
	if during.Name() != os.DevNull {
		t.Errorf("os.Stdin during fn = %q, want %q", during.Name(), os.DevNull)
	}
	if os.Stdin != prev {
		t.Error("os.Stdin was not restored after fn")
	}
}

// TestExecuteWithoutProbe_UsesGivenHandler pins that a root error is drawn by
// the caller's handler, not a hard-coded one: forgectl-tmux passes its own.
func TestExecuteWithoutProbe_UsesGivenHandler(t *testing.T) {
	want := errors.New("boom")
	root := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return want }}
	root.SetArgs([]string{})
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	var got error
	handler := func(w io.Writer, _ fang.Styles, err error) {
		got = err
		_, _ = io.WriteString(w, "handled\n")
	}
	err := ExecuteWithoutProbe(context.Background(), root, handler, fang.WithVersion("1.2.3"), fang.WithErrorHandler(handler))
	if !errors.Is(err, want) || !errors.Is(got, want) {
		t.Fatalf("err = %v, handler saw %v; want %v for both", err, got, want)
	}
	if stderr.String() != "handled\n" {
		t.Errorf("stderr = %q, want the handler's output", stderr.String())
	}
	if root.Version != "1.2.3" {
		t.Errorf("root.Version = %q, want fang's version carried over", root.Version)
	}
}
