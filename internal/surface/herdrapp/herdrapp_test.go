// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdrapp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

func reply(stdout string) exec.SensitiveResult {
	return exec.SensitiveResult{Stdout: exec.BoundedOutputForTest([]byte(stdout), exec.OutputComplete),
		Stderr: exec.BoundedOutputForTest(nil, exec.OutputComplete)}
}

func newClient(t *testing.T, fn func(exec.SensitiveCommand) (exec.SensitiveResult, error)) (*Client, *exec.FakeSensitiveRunner) {
	t.Helper()
	run := &exec.FakeSensitiveRunner{RunFunc: fn}
	c, err := New(run, "/Applications/Herdr.app/herdr-app")
	if err != nil {
		t.Fatal(err)
	}
	return c, run
}

func TestNewTabSendsOneJSONObject(t *testing.T) {
	c, run := newClient(t, func(exec.SensitiveCommand) (exec.SensitiveResult, error) {
		return reply(`{"space":"sp1","tab":"tb2","terminal":"t2c4"}`), nil
	})
	p, err := c.NewTab(context.Background(), "sp1", "drift", "/w/a b", []string{"/opt/bin/pi", "--session", "x; rm -rf ~"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Terminal != "t2c4" || p.Tab != "tb2" {
		t.Errorf("placed = %+v", p)
	}
	calls := run.Calls()
	if len(calls) != 1 || calls[0].Kind != exec.KindHerdrAppDo || len(calls[0].Args) != 3 {
		t.Fatalf("calls = %+v", calls)
	}
	want := `{"name":"drift","space":"sp1","folder":"/w/a b","argv":["/opt/bin/pi","--session","x; rm -rf ~"],"focus":false}`
	if !calls[0].Args[0].Equal(exec.MustFixed("do")) || !calls[0].Args[1].Equal(exec.MustFixed("tab.new")) || !calls[0].Args[2].Equal(exec.Opaque(want)) {
		t.Errorf("argv is not do tab.new %s", want)
	}
}

func TestLaunchRefusedBeforeHerdrAppRuns(t *testing.T) {
	c, run := newClient(t, nil)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"relative program": func() error { _, err := c.NewTab(ctx, "sp1", "", "/w", []string{"pi"}); return err },
		"empty argv":       func() error { _, err := c.NewTab(ctx, "sp1", "", "/w", nil); return err },
		"relative folder":  func() error { _, err := c.NewTab(ctx, "sp1", "", "w", []string{"/bin/pi"}); return err },
		"unclean folder":   func() error { _, err := c.NewTab(ctx, "sp1", "", "/w/../x", []string{"/bin/pi"}); return err },
		"bad space id":     func() error { _, err := c.NewTab(ctx, "--help", "", "/w", []string{"/bin/pi"}); return err },
		"escape in name":   func() error { _, err := c.NewSpace(ctx, "a\x1b]0;x\x07", "/w", "", []string{"/bin/pi"}); return err },
		"control in argv":  func() error { _, err := c.Split(ctx, "p1", []string{"/bin/pi", "a\nb"}); return err },
		"bad pane id":      func() error { _, err := c.Split(ctx, "tb1", []string{"/bin/pi"}); return err },
	} {
		if err := call(); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: err = %v, want ErrBadRequest", name, err)
		}
	}
	if n := len(run.Calls()); n != 0 {
		t.Errorf("herdr-app ran %d times", n)
	}
}

func TestErrorReplyIsReported(t *testing.T) {
	c, _ := newClient(t, func(cmd exec.SensitiveCommand) (exec.SensitiveResult, error) {
		r := reply(`{"error":"no space \"sp9\""}`)
		r.ExitCode = 1
		return r, exec.SensitiveErrorForTest(cmd.Kind, exec.OutcomeExit)
	})
	_, err := c.NewTab(context.Background(), "sp9", "", "/w", []string{"/bin/pi"})
	if !errors.Is(err, ErrFailed) || !strings.Contains(err.Error(), "no space") {
		t.Errorf("err = %v", err)
	}
}

func TestReplyWithoutTerminalFails(t *testing.T) {
	c, _ := newClient(t, func(exec.SensitiveCommand) (exec.SensitiveResult, error) { return reply(`{"pane":"p1"}`), nil })
	if _, err := c.Split(context.Background(), "p1", []string{"/bin/pi"}); !errors.Is(err, ErrFailed) {
		t.Errorf("err = %v", err)
	}
}

func TestLayoutPaneOf(t *testing.T) {
	c, _ := newClient(t, func(exec.SensitiveCommand) (exec.SensitiveResult, error) {
		return reply(`{"spaces":[{"id":"sp1","name":"~","folder":"/Users/x","machine":null,"tabs":[{"id":"tb1","name":"a","terminals":[{"terminal":"t2b2","pane":"p8c"}]}]}]}`), nil
	})
	l, err := c.Layout(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := l.PaneOf("t2b2"); !ok || p != "p8c" {
		t.Errorf("PaneOf = %q %v", p, ok)
	}
	if s, ok := l.Space("sp1"); !ok || !s.Local() {
		t.Errorf("space = %+v", s)
	}
}
