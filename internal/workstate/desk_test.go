package workstate

import (
	"testing"

	"github.com/cameronsjo/forgectl/internal/desk"
)

func TestForDeskItem(t *testing.T) {
	zero, one := 0, 1
	cases := []struct {
		name string
		it   desk.Item
		want Work
	}{
		{"waiting", desk.Item{State: desk.StateWaiting}, Work{Status: Blocked, On: Operator, Reason: "approve or skip"}},
		{"refused", desk.Item{State: desk.StateRefused, Refusal: "too large"}, Work{Status: Blocked, On: Operator, Reason: "refused: too large"}},
		{"held", desk.Item{State: desk.StateHeld, Hold: "after 03-build"}, Work{Status: Queued, Reason: "held: after 03-build"}},
		{"running", desk.Item{State: desk.StateRunning}, Work{Status: Working}},
		{"lost", desk.Item{State: desk.StateLost}, Work{Status: Stalled, Reason: "run lost: its owner died before it ended"}},
		{"done, exit 0", desk.Item{State: desk.StateDone, ExitCode: &zero}, Work{Status: Resolved, Evidence: "exit 0"}},
		{"done, exit 1 is not resolved", desk.Item{State: desk.StateDone, ExitCode: &one}, Work{Status: Blocked, On: Operator, Reason: "failed: exit 1"}},
		{"done, no exit code", desk.Item{State: desk.StateDone}, Work{Status: Blocked, On: Operator, Reason: "ended with no exit code recorded"}},
		{"skipped", desk.Item{State: desk.StateSkipped, Meta: desk.Meta{SkipReason: "stale"}}, Work{Status: Dropped, Reason: "skipped: stale"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ForDeskItem(c.it); got != c.want {
				t.Errorf("ForDeskItem = %+v, want %+v", got, c.want)
			}
		})
	}
}
