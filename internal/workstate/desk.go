package workstate

import (
	"fmt"

	"github.com/cameronsjo/forgectl/internal/desk"
)

// ForDeskItem maps a desk item. A done item ended its run, but only exit 0
// met its goal: any other exit leaves it blocked on the operator until they
// rerun or prune it.
func ForDeskItem(it desk.Item) Work {
	switch it.State {
	case desk.StateWaiting:
		return Work{Status: Blocked, On: Operator, Reason: "approve or skip"}
	case desk.StateRefused:
		reason := "refused"
		if it.Refusal != "" {
			reason = "refused: " + it.Refusal
		}
		return Work{Status: Blocked, On: Operator, Reason: reason}
	case desk.StateHeld:
		// It turns waiting on its own once what holds it clears.
		reason := "held"
		if it.Hold != "" {
			reason = "held: " + it.Hold
		}
		return Work{Status: Queued, Reason: reason}
	case desk.StateRunning:
		return Work{Status: Working}
	case desk.StateLost:
		return Work{Status: Stalled, Reason: "run lost: its owner died before it ended"}
	case desk.StateDone:
		switch {
		case it.ExitCode == nil:
			return Work{Status: Blocked, On: Operator, Reason: "ended with no exit code recorded"}
		case *it.ExitCode == 0:
			return Work{Status: Resolved, Evidence: "exit 0"}
		default:
			return Work{Status: Blocked, On: Operator, Reason: fmt.Sprintf("failed: exit %d", *it.ExitCode)}
		}
	case desk.StateSkipped:
		reason := "skipped"
		if it.Meta.SkipReason != "" {
			reason = "skipped: " + it.Meta.SkipReason
		}
		return Work{Status: Dropped, Reason: reason}
	}
	return Work{Status: Stalled, Reason: "unknown desk state " + string(it.State)}
}
