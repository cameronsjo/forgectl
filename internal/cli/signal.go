package cli

import (
	"context"
	"time"

	"github.com/cameronsjo/forgectl/internal/notify"
)

// The operator signal the desk sends: a macOS notification. The pane-state
// argv is herdr.ReportBlockedArgs and herdr.ReleaseAgentArgs, which take the
// pane as an explicit operand.

// signalTimeout bounds each macOS notification. A signal is a courtesy: a
// hung sender must not hold up the desk operation that raised it. notify
// splits it evenly over the senders it may still need (herdr-app,
// terminal-notifier, osascript), so each keeps about a second.
const signalTimeout = 3 * time.Second

// sendMacSignal posts one macOS notification through post, bounded by
// signalTimeout. post is internal/notify's Notify or a test seam over it:
// the title and body reach the sender as argv, capped and rendered inert
// there, never spliced into a script or a shell string.
func sendMacSignal(ctx context.Context, post func(context.Context, notify.Message) (notify.Sent, error), m notify.Message) (notify.Sent, error) {
	c, cancel := context.WithTimeout(ctx, signalTimeout)
	defer cancel()
	return post(c, m)
}
