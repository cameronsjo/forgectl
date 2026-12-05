//go:build unix

package tui

import (
	"regexp"
	"strings"

	"github.com/cameronsjo/forgectl/internal/desk"
)

// deskFailTailBytes is how much of a failed run's log the focus panel reads:
// enough for its last lines, far less than the log view's tail.
const deskFailTailBytes = 8 << 10

// exitLine is the line the runner ends a log with.
var exitLine = regexp.MustCompile(`^EXIT=-?[0-9]+$`)

// deskFailReader is the part of *desk.Desk LoadDeskFailures reads through.
type deskFailReader interface {
	LogTail(name string, maxBytes int64) ([]byte, bool, error)
	BatchStatus(name string) ([]desk.StepStatus, error)
}

// LoadDeskFailures reads what the focus panel shows for each failed run in
// snap.Done that the queue panel can list (#1484): the last lines of its log,
// sanitized as the log view sanitizes them, into tails, and a batch's step
// states into steps. A log or status that cannot be read is left out; the
// panel then falls back to its hint.
func LoadDeskFailures(d deskFailReader, snap *desk.Snapshot, tails map[string][]string, steps map[string][]desk.StepStatus) {
	if snap == nil {
		return
	}
	for i, it := range snap.Done {
		if i == deskRecentMax {
			break
		}
		if doneKind(it) != rowFailed {
			continue
		}
		if data, _, err := d.LogTail(it.Name, deskFailTailBytes); err == nil {
			tails[it.Name] = failTail(string(data), deskFocusBodyMax)
		}
		if it.Kind == desk.KindBatch {
			if s, err := d.BatchStatus(it.Name); err == nil {
				steps[it.Name] = s
			}
		}
	}
}

// failTail is the last n non-blank lines of a log, through pagerLines so
// they are as inert as the log view's. The runner's closing EXIT= line is
// left out: the panel's head already shows the exit code.
func failTail(text string, n int) []string {
	var out []string
	for _, l := range pagerLines(text, true) {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	if len(out) > 0 && exitLine.MatchString(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	return out[max(len(out)-n, 0):]
}
