package hcadapter

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// TestParseKeyIsAFixedList: the keys that pick an option (enter, space, a
// digit), a combination, another spelling and any text are all refused, so
// none can reach a dialog.
func TestParseKeyIsAFixedList(t *testing.T) {
	for _, k := range Keys() {
		if got, err := ParseKey(string(k)); err != nil || got != k {
			t.Errorf("ParseKey(%q) = %q, %v", k, got, err)
		}
	}
	if got := Keys(); !slices.Equal(got, []Key{"esc", "up", "down", "tab"}) {
		t.Errorf("Keys = %v; a new key must be shown to approve nothing on a permission, trust or MCP dialog first", got)
	}
	for _, s := range []string{"", "enter", "return", "space", " ", "y", "1", "ESC", "esc ", "esc enter", "esc,enter", "shift+tab", "ctrl+c", "\r", "\x1b", "--force", "hello"} {
		if k, err := ParseKey(s); err == nil {
			t.Errorf("ParseKey(%q) = %q, want a refusal", s, k)
		}
	}
}

func TestPressKeyReadsTheScreenLast(t *testing.T) {
	want := map[Key]exec.Arg{KeyEsc: exec.MustFixed("esc"), KeyUp: exec.MustFixed("up"), KeyDown: exec.MustFixed("down"), KeyTab: exec.MustFixed("tab")}
	for _, key := range Keys() {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		run := f.runner()
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		ref := startWorker(t, f, a)
		f.verbs = nil
		var saw Worker
		if err := a.PressKey(context.Background(), ref, key, func(w Worker) error { saw = w; return nil }); err != nil {
			t.Fatal(err)
		}
		// The screen alone (no --lines), so scrollback is never judged.
		if saw.Text != "the screen" || saw.Status != StatusIdle || !saw.Live {
			t.Errorf("%s: allow saw %+v", key, saw)
		}
		if n := len(f.verbs); n < 2 || f.verbs[n-2] != "read" || f.verbs[n-1] != "keys" {
			t.Errorf("%s: calls %v, want the screen read right before the key", key, f.verbs)
		}
		last, _ := run.Last()
		args := []exec.Arg{exec.MustFixed("keys"), exec.MustFixed("--json"), exec.EndOfOptions(), exec.Opaque("t1"), want[key]}
		if !slices.EqualFunc(last.Args, args, exec.Arg.Equal) || last.Kind != exec.KindHcKeys {
			t.Errorf("%s: the last call is not hc keys --json -- t1 %s", key, key)
		}
	}
}

// TestPressKeyRefusals: each refusal sends no key.
func TestPressKeyRefusals(t *testing.T) {
	yes := func(Worker) error { return nil }
	for name, tc := range map[string]struct {
		key    Key
		allow  func(Worker) error
		change func(*fakeHC)
	}{
		"allow refuses": {KeyEsc, func(Worker) error { return errors.New("a permission prompt") }, func(*fakeHC) {}},
		"enter":         {Key("enter"), yes, func(*fakeHC) {}},
		"gone":          {KeyEsc, yes, func(f *fakeHC) { delete(f.terminals, "t1") }},
		"finished": {KeyEsc, yes, func(f *fakeHC) {
			f.terminals["t1"] = strings.Replace(f.terminals["t1"], `"state":"live"`, `"state":"finished"`, 1)
		}},
		"another terminal at the address": {KeyEsc, yes, func(f *fakeHC) {
			f.terminals["t1"] = getReply("t1", "someone-else", 1, "live", `{"app":"claude-code","state":"blocked"}`)
		}},
		"partial screen": {KeyEsc, yes, func(f *fakeHC) { f.partialScreen = true }},
		"another core":   {KeyEsc, yes, func(f *fakeHC) { f.coreID = "core2" }},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
			a := newTestAdapter(t, f, "")
			ref := startWorker(t, f, a)
			tc.change(f)
			f.verbs = nil
			if err := a.PressKey(context.Background(), ref, tc.key, tc.allow); !errors.Is(err, ErrSendRefused) {
				t.Errorf("err = %v, want ErrSendRefused", err)
			}
			if slices.Contains(f.verbs, "keys") {
				t.Errorf("a key was sent: %v", f.verbs)
			}
		})
	}
}

// TestPressKeyErrorKinds: hc's own refusals are refusals; any other failure
// may have delivered the key.
func TestPressKeyErrorKinds(t *testing.T) {
	for kind, want := range map[string]error{
		kindBlocked: ErrSendRefused, kindFinished: ErrSendRefused, kindNotFound: ErrSendRefused,
		kindInvalidParams: ErrSendRefused, "internal": ErrSendFailed,
	} {
		f := &fakeHC{coreID: "core1", terminals: map[string]string{}}
		inner := f.runner()
		run := &exec.FakeSensitiveRunner{RunFunc: func(cmd exec.SensitiveCommand) (exec.SensitiveResult, error) {
			if cmd.Kind == exec.KindHcKeys {
				return fail(cmd.Kind, `{"error":{"kind":"`+kind+`","message":"no"}}`, 1)
			}
			return inner.RunFunc(cmd)
		}}
		a, err := New(run, "/usr/local/bin/hc", func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		ref := startWorker(t, f, a)
		if err := a.PressKey(context.Background(), ref, KeyEsc, func(Worker) error { return nil }); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", kind, err, want)
		}
	}
}
