package fangsafe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/fang"
	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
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

// TestThemeFromConfig_ExplicitMode pins that [theme] mode reaches the plugin
// binaries' fang frames: light renders the light palette, dark the dark one,
// whether or not fang's probe is trusted.
func TestThemeFromConfig_ExplicitMode(t *testing.T) {
	for _, c := range []struct {
		mode     string
		wantDark bool
		wantFg   string
	}{{"light", false, "#20203e"}, {"dark", true, "#e8e6e1"}} {
		var warn bytes.Buffer
		th := ThemeFromConfig(config.ThemeConfig{Mode: c.mode}, &warn, "forgectl-test")
		if warn.Len() != 0 {
			t.Errorf("%s: unexpected warning %q", c.mode, warn.String())
		}
		if th.IsDark() != c.wantDark {
			t.Errorf("%s: IsDark() = %v, want %v", c.mode, th.IsDark(), c.wantDark)
		}
		for _, trust := range []bool{false, true} {
			if got := hexOf(th.Fang(trust)(nil).Base); got != c.wantFg {
				t.Errorf("%s (trust %v): fang Base = %s, want %s", c.mode, trust, got, c.wantFg)
			}
		}
	}
}

func TestThemeFromConfig_BadThemeWarnsOnce(t *testing.T) {
	var warn bytes.Buffer
	th := ThemeFromConfig(config.ThemeConfig{Mode: "sepia"}, &warn, "forgectl-test")
	if got := strings.Count(warn.String(), "\n"); got != 1 || !strings.HasPrefix(warn.String(), "forgectl-test: [theme] ignored: ") {
		t.Errorf("warning = %q, want one line naming the binary", warn.String())
	}
	if th.IsDark() != theme.Default().IsDark() {
		t.Error("bad [theme]: want the default theme")
	}
}

func hexOf(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

func TestArgvAsksJSON(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"list"}, false},
		{[]string{"list", "--json"}, true},
		{[]string{"--json", "list"}, true},
		{[]string{"list", "--json=1"}, true},
		{[]string{"list", "--json", "--json=false"}, false},
		{[]string{"list", "--json", "--json=maybe"}, true},
		{[]string{"list", "--", "--json"}, false},
		{[]string{"list", "--jsonl"}, false},
	} {
		if got := ArgvAsksJSON(c.args); got != c.want {
			t.Errorf("ArgvAsksJSON(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}
