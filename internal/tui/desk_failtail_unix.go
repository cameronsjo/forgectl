//go:build unix

package tui

import (
	"regexp"
	"strings"
	"time"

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

// LoadDeskFailures reads what the focus panel shows for each failed run that
// deskRows lists as of now (the same recent-run window, so an old failure is
// not read again every scan) (#1484): the last lines of its log, sanitized as
// the log view sanitizes them, by name in tails, and a batch's step states,
// by name in steps. A log or status that cannot be read is left out; the
// panel then falls back to its hint.
func LoadDeskFailures(d deskFailReader, snap *desk.Snapshot, now time.Time) (tails map[string][]string, steps map[string][]desk.StepStatus) {
	tails, steps = map[string][]string{}, map[string][]desk.StepStatus{}
	if snap == nil {
		return tails, steps
	}
	for i, it := range snap.Done { // most recent first, as deskRows reads them
		if i == deskRecentMax || it.Ended.IsZero() || now.Sub(it.Ended) > deskRecentDone {
			break
		}
		if doneKind(it) != rowFailed {
			continue
		}
		if data, cut, err := d.LogTail(it.Name, deskFailTailBytes); err == nil {
			tails[it.Name] = cutTail(string(data), cut)
		}
		if it.Kind == desk.KindBatch {
			if s, err := d.BatchStatus(it.Name); err == nil {
				steps[it.Name] = s
			}
		}
	}
	return tails, steps
}

// failCutMark leads a line whose start was cut off: the panel shows such a
// line's end, where its error is, rather than its start.
const failCutMark = "…"

// cutTail is failTail of a log tail that LogTail may have cut. A cut tail
// starts mid-line, and that partial line is not shown, unless it is all the
// tail holds (one line longer than the read, perhaps with the EXIT= line
// after it): then its end is shown, marked with failCutMark, rather than
// nothing.
func cutTail(text string, cut bool) []string {
	if !cut {
		return failTail(text, deskFocusBodyMax)
	}
	partial, rest, _ := strings.Cut(text, "\n")
	if tail := failTail(rest, deskFocusBodyMax); len(tail) > 0 {
		return tail
	}
	tail := failTail(partial, 1)
	if len(tail) == 0 {
		return nil
	}
	return []string{failCutMark + tail[0]}
}

// failTail is the last n non-blank lines of a log, through pagerLines so
// they are as inert as the log view's. The runner's EXIT= line is left out
// (the last one, which a leftover process may have written after): the
// panel's head already shows the exit code.
func failTail(text string, n int) []string {
	var out []string
	for _, l := range pagerLines(text, true) {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	for i := len(out) - 1; i >= 0; i-- {
		if exitLine.MatchString(out[i]) {
			out = append(out[:i], out[i+1:]...)
			break
		}
	}
	return out[max(len(out)-n, 0):]
}
