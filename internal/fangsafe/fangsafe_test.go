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
		{"screen", true, tty("screen"), true},
		{"TERM=dumb", true, tty("dumb"), true},
		{"NO_COLOR", true, theme.Env{StdinTTY: true, StdoutTTY: true, Term: "xterm", NoColor: true}, true},
		{"stdout not a tty", false, tty("dumb"), false},
		{"stdin not a tty", true, theme.Env{StdoutTTY: true, Term: "dumb"}, false},
	}
	// An explicit mode is an answer, so the query is not wanted there either.
	for _, m := range []theme.Mode{theme.ModeLight, theme.ModeDark} {
		if !ProbeUnsafeFor(true, m, tty("xterm-256color")) {
			t.Errorf("mode %v on a clean tty: got false, want true", m)
		}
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

// TestExecute_NoProbeUsesGivenHandler pins that on the probe-free path a root
// error is drawn by the handler Execute is given, even when opts carry a
// different one: each plugin binary names its own.
func TestExecute_NoProbeUsesGivenHandler(t *testing.T) {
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
	wrong := func(io.Writer, fang.Styles, error) { t.Error("the opts handler ran; want the one passed to Execute") }
	err := Execute(context.Background(), root, true, handler, fang.WithVersion("1.2.3"), fang.WithErrorHandler(wrong))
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

func TestTrustsProbeFor(t *testing.T) {
	tty := theme.Env{StdinTTY: true, StdoutTTY: true, Term: "xterm-256color"}
	if !TrustsProbeFor(true, tty) {
		t.Error("clean tty, fang probed: got false, want true")
	}
	if TrustsProbeFor(false, tty) {
		t.Error("fang did not probe: got true, want false")
	}
	if TrustsProbeFor(true, theme.Env{StdinTTY: true, StdoutTTY: true, Term: "dumb"}) {
		t.Error("TERM=dumb: got true, want false")
	}
}
