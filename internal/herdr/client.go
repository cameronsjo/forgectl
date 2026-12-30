package herdr

import (
	"context"
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/herdr/wire"
)

// Binary is the herdr executable the client runs.
const Binary = "herdr"

// Client talks to the herdr session the process runs in.
type Client struct {
	runner exec.Runner
}

// New returns a Client over r. It performs no session check; see [CheckSession].
func New(r exec.Runner) *Client {
	return &Client{runner: r}
}

// Panes lists every pane in the session. Each pane carries its tab_id and
// terminal_id, which is how a caller finds a pane again after a move.
func (c *Client) Panes(ctx context.Context) ([]Pane, error) {
	args := []string{"pane", "list"}
	r, err := read[struct {
		Panes *[]Pane `json:"panes"`
	}](ctx, c, args...)
	if err != nil {
		return nil, err
	}
	return need(r.Panes, "panes", args)
}

// Agents lists every pane that hosts a recognized coding agent.
func (c *Client) Agents(ctx context.Context) ([]Agent, error) {
	args := []string{"agent", "list"}
	r, err := read[struct {
		Agents *[]Agent `json:"agents"`
	}](ctx, c, args...)
	if err != nil {
		return nil, err
	}
	return need(r.Agents, "agents", args)
}

// PaneGet fetches one pane by id.
func (c *Client) PaneGet(ctx context.Context, paneID string) (Pane, error) {
	if err := checkID("pane id", paneID); err != nil {
		return Pane{}, err
	}
	args := []string{"pane", "get", paneID}
	r, err := read[struct {
		Pane *Pane `json:"pane"`
	}](ctx, c, args...)
	if err != nil {
		return Pane{}, err
	}
	return need(r.Pane, "pane", args)
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	out, err := c.runner.Run(ctx, Binary, args...)
	if err != nil {
		return "", classify(args, err)
	}
	return out, nil
}

// read runs a herdr command and decodes the "result" member of its
// {"id","result"} envelope into T through [wire.DecodeResult]: the envelope's
// id is ignored, unknown fields are tolerated, and a missing or null result
// fails closed. A reply that is herdr's error envelope returns that *[Error].
// Fields that must be present are pointers in T; see [need].
func read[T any](ctx context.Context, c *Client, args ...string) (T, error) {
	var zero T
	out, err := c.run(ctx, args...)
	if err != nil {
		return zero, err
	}
	if e := refusal([]byte(out)); e != nil {
		return zero, e
	}
	r, err := wire.DecodeResult[T]([]byte(out))
	switch {
	case errors.Is(err, wire.ErrNoResult):
		return zero, fmt.Errorf("herdr %s: response has no result", argvText(args))
	case err != nil:
		return zero, fmt.Errorf("herdr %s: %w", argvText(args), err)
	}
	return r, nil
}

// need returns *p, or an error when the member was absent or null. An empty
// list is present (`[]`); a renamed or missing key is not, and must not read
// as an empty session.
func need[P any](p *P, key string, args []string) (P, error) {
	if p == nil {
		var zero P
		return zero, fmt.Errorf("herdr %s: response has no %q", argvText(args), key)
	}
	return *p, nil
}

// checkID refuses an id or label that is not one safe herdr operand, by
// [wire.CheckOperand]: empty, read as a flag, longer than
// [wire.MaxOperandLen], not valid UTF-8, or carrying a control, bidi or
// invisible character.
func checkID(what, id string) error {
	if err := wire.CheckOperand(id); err != nil {
		if errors.Is(err, wire.ErrEmptyOperand) {
			return errors.New("herdr: empty " + what)
		}
		if errors.Is(err, wire.ErrLongOperand) {
			return fmt.Errorf("herdr: %s %w", what, err)
		}
		return fmt.Errorf("herdr: %s %q %w", what, id, err)
	}
	return nil
}
