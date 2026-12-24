package hcadapter

import (
	"context"
	"fmt"
	"strings"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// Key is one key PressKey may send. The set is closed, and no key in it
// approves anything on Claude Code's permission, folder-trust or MCP dialog
// (measured on 2.1.357): esc declines, up and down move the highlight, and
// tab opens a permission prompt's comment field. Enter picks the highlighted
// option, which on a permission prompt is Yes, so it is not here, and neither
// is space, which toggles an option.
type Key string

// The keys PressKey sends, as `hc keys` names them.
const (
	KeyEsc  Key = "esc"
	KeyUp   Key = "up"
	KeyDown Key = "down"
	KeyTab  Key = "tab"
)

// Keys is every key PressKey sends, in the order help lists them.
func Keys() []Key { return []Key{KeyEsc, KeyUp, KeyDown, KeyTab} }

// arg is the key's argv token, a literal for each member so no other text can
// reach hc keys.
func (k Key) arg() (exec.Arg, bool) {
	switch k {
	case KeyEsc:
		return exec.MustFixed("esc"), true
	case KeyUp:
		return exec.MustFixed("up"), true
	case KeyDown:
		return exec.MustFixed("down"), true
	case KeyTab:
		return exec.MustFixed("tab"), true
	}
	return exec.Arg{}, false
}

// ParseKey returns the key s names, exactly as Keys spells it.
func ParseKey(s string) (Key, error) {
	if _, ok := Key(s).arg(); ok {
		return Key(s), nil
	}
	names := make([]string, 0, len(Keys()))
	for _, k := range Keys() {
		names = append(names, string(k))
	}
	return "", fmt.Errorf("the key must be one of %s", strings.Join(names, ", "))
}

// PressKey sends one key to the worker with `hc keys`, when allow accepts
// what its terminal shows.
//
// hc keys takes no condition the way send takes --if, so the order carries the
// check: prove the terminal is forgectl's and live, read its screen, ask
// allow, press. The screen read is the last call before the key, which leaves
// one hc round trip in which the screen can change. The key set is what makes
// that window tolerable: a key that lands on a dialog drawn inside it cannot
// approve it. An esc there can still decline that dialog, close an answer a
// person just started, or interrupt a turn that just resumed.
//
// allow gets the visible screen alone, with no history, so a dialog in the
// scrollback is never judged. A screen hc could not return whole is refused.
//
// Every failure before hc is asked for the key wraps ErrSendRefused: nothing
// was pressed. ErrSendFailed means it may have been.
func (a *Adapter) PressKey(ctx context.Context, ref backend.Ref, key Key, allow func(Worker) error) error {
	arg, ok := key.arg()
	if !ok {
		return fmt.Errorf("%w: %q is not a key forgectl sends", ErrSendRefused, string(key))
	}
	t, err := a.owned(ctx, ref)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSendRefused, err)
	}
	if t.State != stateLive {
		return fmt.Errorf("%w: the worker's program has exited", ErrSendRefused)
	}
	w, err := a.readTerminal(ctx, t)
	if err == nil && !w.Complete {
		err = errIncomplete
	}
	if err == nil {
		err = allow(w)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSendRefused, err)
	}
	res, runErr := a.run.RunSensitive(ctx, a.command(exec.KindHcKeys,
		exec.MustFixed("keys"),
		exec.MustFixed("--json"),
		exec.EndOfOptions(),
		exec.Opaque(t.Address),
		arg,
	))
	if runErr == nil {
		return nil
	}
	switch kind := errorKind(res.Stderr); kind {
	case kindNotFound:
		return fmt.Errorf("%w: %w", ErrSendRefused, ErrWorkerGone)
	case kindBlocked, kindFinished:
		return fmt.Errorf("%w: hc reports %s", ErrSendRefused, refusalKind(kind))
	case kindInvalidParams:
		return fmt.Errorf("%w: this hc does not take the key %q", ErrSendRefused, string(key))
	}
	return fmt.Errorf("%w: hc keys: %v", ErrSendFailed, classifyRunError(runErr))
}
