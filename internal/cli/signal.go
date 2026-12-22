package cli

import (
	"context"
	"time"

	"github.com/cameronsjo/forgectl/internal/notify"
)

// The operator signals the desk and the surface drain share. Each caller
// picks its own pane: the desk marks the pane of the session that queued an
// item, the drain the worker's own pane from its ledger ref. The pane-state
// argv itself is herdr.ReportBlockedArgs and herdr.ReleaseAgentArgs, which
// take the pane as an explicit operand.

// signalTimeout bounds each macOS notification. A signal is a courtesy: a
// hung sender must not hold up the queue operation or the drain tick that
// raised it. notify gives terminal-notifier at most half, so the osascript
// fallback keeps about a second, the whole budget it had before
// terminal-notifier existed.
const signalTimeout = 2 * time.Second

// sendMacSignal posts one macOS notification through post, bounded by
// signalTimeout. post is internal/notify's Notify or a test seam over it:
// the title and body reach the sender as argv, capped and rendered inert
// there, never spliced into a script or a shell string.
func sendMacSignal(ctx context.Context, post func(context.Context, notify.Message) (notify.Sent, error), m notify.Message) (notify.Sent, error) {
	c, cancel := context.WithTimeout(ctx, signalTimeout)
	defer cancel()
	return post(c, m)
}
