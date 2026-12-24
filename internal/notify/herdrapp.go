package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// The herdr-app sender. `herdr-app do <command> <args>` asks the running
// window to act: it prints one JSON reply and exits 0, or exits 1 with an
// "error" in the reply (macOS does not allow its notifications, or the window
// is older than the CLI), or exits 2 when no window is open.

// herdr-app's notification commands.
const (
	appCmdNotify   = "app.notify"
	appCmdWithdraw = "app.withdraw_notification"
)

// maxAppErrorRunes caps herdr-app's own error text in a returned error.
const maxAppErrorRunes = 200

// errNoAppCommand means the installed herdr-app does not have the command. It
// is not a failure: the next sender posts, and nothing needs fixing.
var errNoAppCommand = errors.New("herdr-app does not have the command")

// appNotice is app.notify's arguments.
type appNotice struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	Tag      string `json:"tag,omitempty"`
	Terminal string `json:"terminal,omitempty"`
}

// appNotify posts through herdr-app. A group or terminal idPattern rejects is
// left out, as for terminal-notifier.
func (c *Client) appNotify(ctx context.Context, app, title, body string, m Message) error {
	n := appNotice{Title: title, Body: body}
	if idPattern.MatchString(m.Group) {
		n.Tag = m.Group
	}
	if idPattern.MatchString(m.Terminal) {
		n.Terminal = m.Terminal
	}
	return c.appDo(ctx, app, appCmdNotify, n)
}

// appWithdraw removes the banner appNotify posted under group.
func (c *Client) appWithdraw(ctx context.Context, app, group string) error {
	return c.appDo(ctx, app, appCmdWithdraw, struct {
		Tag string `json:"tag"`
	}{group})
}

// appDo runs one herdr-app command, when the installed herdr-app has it.
//
// The arguments go as one JSON object, not as --title and --body flags:
// herdr-app reads a flag's value as JSON when it parses as JSON, so a body of
// `42` or `null` would arrive as a number or nothing.
func (c *Client) appDo(ctx context.Context, app, command string, args any) error {
	if err := c.appHas(ctx, app, command); err != nil {
		return err
	}
	payload, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("encode %s arguments: %w", command, err)
	}
	argv := []string{"do", command, string(payload)}
	// The payload is an item's text: keep it out of the debug log and of the
	// error, which reaches a warning line.
	out, err := c.run.Run(exec.WithOpaqueArgs(ctx, len(argv)-1, 1), app, argv...)
	if err != nil {
		return withAppReason(err)
	}
	var reply struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return fmt.Errorf("%s: the reply is not JSON: %w", command, err)
	}
	// Anything but a plain yes counts as not posted: a second banner is
	// better than none.
	if !reply.OK {
		return fmt.Errorf("%s: the reply does not say ok", command)
	}
	return nil
}

// appHas asks herdr-app for its command list, which it prints without an open
// window, and returns errNoAppCommand when command is not in it. Asking first
// keeps a herdr-app from before app.notify from failing every notification.
func (c *Client) appHas(ctx context.Context, app, command string) error {
	out, err := c.run.Run(ctx, app, "commands")
	if err != nil {
		return fmt.Errorf("list commands: %w", err)
	}
	var list []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return fmt.Errorf("list commands: not JSON: %w", err)
	}
	for _, e := range list {
		if e.Name == command {
			return nil
		}
	}
	return errNoAppCommand
}

// withAppReason adds the "error" of herdr-app's reply to err. The reply is on
// stdout, which a CommandError does not render.
func withAppReason(err error) error {
	var ce *exec.CommandError
	if !errors.As(err, &ce) {
		return err
	}
	var reply struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(redact.Text(ce.Output)), &reply) != nil || reply.Error == "" {
		return err
	}
	return fmt.Errorf("%w: herdr-app said: %s", err, termsafe.SafeLineMax(reply.Error, maxAppErrorRunes))
}
