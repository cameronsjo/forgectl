// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package runview

import (
	"math"
	"strconv"
	"time"
)

// The layouts a lens can ask the live view for.
const (
	LayoutList = "list"
	LayoutFlow = "flow"
)

// Counter is an event field whose numbers a lens adds up over the run.
type Counter struct {
	Field, Label string
	// Rate also asks for the total per minute.
	Rate bool
}

// Total is a counter over some events.
type Total struct {
	Counter
	// Total is the sum of the field, and Events how many events carried it.
	Total  int64
	Events int
	// PerMinute is Total over the time the events span, or 0 when they span
	// less than a second or carry no times.
	PerMinute float64
}

// CountTotals adds up each counter over events, in the counters' order. A
// value that is not a whole number of zero or more is left out, and a sum past
// the largest int64 stops there. The time counted runs from the first event
// with a time to the last, or to now when now is later. A start after an end
// is the app running again in the same log, so the count begins again there,
// as the fold's does.
func CountTotals(counters []Counter, events []Event, now time.Time) []Total {
	out := make([]Total, len(counters))
	for i, c := range counters {
		out[i].Counter = c
	}
	var first, last time.Time
	ended := false
	for _, e := range events {
		switch a, _ := e.field(LensActionField); Action(a) {
		case ActionEnd:
			ended = true
		case ActionStart:
			if ended {
				ended, first, last = false, time.Time{}, time.Time{}
				for i, c := range counters {
					out[i] = Total{Counter: c}
				}
			}
		}
		if !e.Time.IsZero() {
			if first.IsZero() || e.Time.Before(first) {
				first = e.Time
			}
			if e.Time.After(last) {
				last = e.Time
			}
		}
		for i := range out {
			v, ok := e.field(out[i].Field)
			if !ok {
				continue
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				continue
			}
			out[i].Events++
			if out[i].Total > math.MaxInt64-n {
				out[i].Total = math.MaxInt64
				continue
			}
			out[i].Total += n
		}
	}
	if first.IsZero() {
		return out
	}
	if now.After(last) {
		last = now
	}
	if span := last.Sub(first); span >= time.Second {
		for i := range out {
			out[i].PerMinute = float64(out[i].Total) / span.Minutes()
		}
	}
	return out
}
