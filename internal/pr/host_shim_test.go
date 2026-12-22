package pr

import (
	"context"

	"github.com/cameronsjo/forgectl/internal/tmux"
)

// These two keep tests written against the tmux calls themselves unedited, so
// they still prove what they did before the host interface existed. Both run
// the production code the names used to belong to.

func (c *Client) ensureSession(ctx context.Context) (tmux.SessionIdentity, error) {
	return c.host.(*tmuxHost).ensureSession(ctx)
}

func newDispatch(ref Ref, window tmux.WindowIdentity) Dispatch {
	return dispatchOf(ref, tmuxReview(window))
}
