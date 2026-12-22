// Package drainwork maps the work queue's states, a queue row's and the drain
// process's, onto the shared status vocabulary in internal/workstate. It is
// apart from workstate so that desk, which shares the vocabulary, does not
// import the queue.
package drainwork

import (
	"fmt"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/surface/drain"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/workstate"
)

// ForQueueRow maps a drain queue row. A queue state that is terminal for the
// queue is not always an end of the work: reported is delivered and failed is
// blocked, because someone still has to verify or decide.
func ForQueueRow(r worker.QueueRow) workstate.Work {
	switch r.State {
	case worker.QueueQueued:
		return workstate.Work{Status: workstate.Queued}
	case worker.QueueClaimed, worker.QueueLaunched:
		return workstate.Work{Status: workstate.Working}
	case worker.QueueNeedsYou:
		return workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "worker at a prompt or idle with no report"}
	case worker.QueueReported:
		if r.PRClosedAt != nil {
			return workstate.Work{Status: workstate.Delivered, On: workstate.Operator, Reason: "PR closed unmerged; the drain closes the worker after a grace period"}
		}
		return workstate.Work{Status: workstate.Delivered, On: verifierFor(r.Batch), Reason: "review the report and PR"}
	case worker.QueueFailed:
		return workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "failed: retry or drop"}
	case worker.QueueClosed:
		if n, ok := drain.MergedPR(r.LastError); ok {
			return workstate.Work{Status: workstate.Resolved, Evidence: fmt.Sprintf("merged PR #%d", n)}
		}
		if r.PRClosedAt != nil {
			return workstate.Work{Status: workstate.Dropped, Reason: "PR closed unmerged"}
		}
		return workstate.Work{Status: workstate.Dropped, Reason: "closed with no merge recorded"}
	case worker.QueueExpired:
		return workstate.Work{Status: workstate.Expired, Reason: "sat queued too long and was never launched"}
	}
	return workstate.Work{Status: workstate.Stalled, Reason: "unknown queue state " + string(r.State)}
}

// operatorPauses are the pause kinds the drain cannot clear by itself: each
// needs a fix and the next drain start. The others retry every tick.
var operatorPauses = []drain.PauseKind{drain.PauseConfig, drain.PauseGitHubAuth, drain.PauseLaunchConfig}

// ForDrain maps the drain process. status is drain.Effective's value,
// pauseReason the joined "kind: reason; …" text drain.json records, and
// waiting the rows that are queued or live. A stopped drain with nothing
// waiting makes no claim: the zero Work, which callers omit.
func ForDrain(status, pauseReason string, waiting int) (workstate.Work, bool) {
	switch status {
	case drain.StatusRunning:
		return workstate.Work{Status: workstate.Working}, true
	case drain.StatusPaused:
		kinds := pauseKinds(pauseReason)
		on := workstate.System
		for _, k := range kinds {
			// An unknown kind is a newer binary's: the operator reads it.
			if slices.Contains(operatorPauses, drain.PauseKind(k)) || !knownPause(k) {
				on = workstate.Operator
			}
		}
		if len(kinds) == 0 {
			on = workstate.Operator
		}
		reason := "paused"
		if len(kinds) > 0 {
			reason = "paused: " + strings.Join(kinds, ", ")
		}
		return workstate.Work{Status: workstate.Blocked, On: on, Reason: reason}, true
	case drain.StatusStale:
		return workstate.Work{Status: workstate.Stalled, Reason: "the drain's last tick is stale"}, true
	case drain.StatusStopped:
		if waiting > 0 {
			return workstate.Work{Status: workstate.Blocked, On: workstate.Operator, Reason: "drain stopped with rows waiting"}, true
		}
		return workstate.Work{}, false
	}
	return workstate.Work{Status: workstate.Stalled, Reason: "unknown drain status " + status}, true
}

func knownPause(k string) bool {
	switch drain.PauseKind(k) {
	case drain.PauseConfig, drain.PauseHerdr, drain.PauseGitHubAuth, drain.PauseLaunchConfig, drain.PauseGitHub:
		return true
	}
	return false
}

// pauseKinds reads the kind prefixes out of drain.Pauses.Reason's
// "kind: reason; kind: reason" form. A reason may itself hold "; ", so only
// a part that starts with a word and ": " counts as a new kind.
func pauseKinds(reason string) []string {
	var kinds []string
	for part := range strings.SplitSeq(reason, "; ") {
		k, _, ok := strings.Cut(part, ": ")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			continue
		}
		if !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	return kinds
}

// chiefOfStaffBatch is the batch prefix the chief of staff gives the rows it
// queues (`cos-<date>`), the only sign on a row that a session will verify
// its report.
const chiefOfStaffBatch = "cos-"

func verifierFor(batch string) workstate.Party {
	if strings.HasPrefix(batch, chiefOfStaffBatch) {
		return workstate.ChiefOfStaff
	}
	return workstate.Operator
}
