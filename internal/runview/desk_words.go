// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package runview

import (
	"strings"

	"github.com/cameronsjo/forgectl/internal/desk"
)

// DeskWords is one event of a desk run in plain words, "test failed · exit 1
// after 0.4s", for the run view's event list (#1490). It is "" for an event
// it has no words for, which the caller shows as written. Every value it uses
// was made inert when the event was read.
func DeskWords(e Event) string {
	get := func(key string) string {
		v, _ := e.field(key)
		return v
	}
	step := e.Step
	if step == "" && strings.HasPrefix(e.Name, "STEP-") {
		return ""
	}
	if step == "run" {
		step = "step run" // or "run done" would read as the whole run ending
	}
	// after is " after 0.4s", or "" when the event carries no length.
	after := func() string {
		if d := get("dur"); d != "" {
			return " after " + d + "s"
		}
		return ""
	}
	switch e.Name {
	case desk.EventRunStart:
		if n := get("steps"); n != "" {
			return "run started · " + count(n, "step", "steps")
		}
		return "run started"
	case deskStepStart:
		if deps := get("deps"); deps != "" {
			return step + " started · after " + strings.ReplaceAll(deps, ",", ", ")
		}
		return step + " started"
	case deskStepEnd:
		if why := get("reason"); why != "" && why != desk.StepOK {
			return "" // rc and reason disagree: show the line as written
		}
		if d := get("dur"); d != "" {
			return step + " done in " + d + "s"
		}
		return step + " done"
	case deskStepFail:
		switch get("reason") {
		case "timeout":
			return step + " timed out" + after()
		case desk.StepCancelled:
			return step + " cancelled" + after()
		}
		if rc := get("rc"); rc != "" {
			return step + " failed · exit " + rc + after()
		}
		return step + " failed" + after()
	case deskStepSkip:
		why := get("reason")
		if dep, ok := strings.CutPrefix(why, "dep-failed:"); ok {
			why = dep + " failed"
		}
		if why == "" {
			return step + " skipped"
		}
		return step + " skipped · " + why
	case desk.EventStepWarn:
		return step + " warning · " + get("msg")
	case deskRunEnd:
		return runEndWords(get)
	case deskRunLost:
		return "run lost · it stopped with no end"
	}
	return ""
}

// runEndWords is a RUN-END in plain words: how it ended, why when the reason
// is not just "failed", and a batch's counts that are not zero.
func runEndWords(get func(string) string) string {
	rc := get("rc")
	var out string
	switch {
	case rc == "0" && (get("reason") == "" || get("reason") == desk.StepOK):
		out = "run finished · exit 0"
	case rc == "" || rc == "0":
		return "" // no exit code, or one its reason contradicts: as written
	default:
		out = "run failed · exit " + rc
		if why := get("reason"); why != "" && why != desk.StepFailed {
			out += " · " + why
		}
	}
	for _, c := range []struct{ key, word string }{{"ok", "ok"}, {"failed", "failed"}, {"skipped", "skipped"}} {
		if n := get(c.key); n != "" && n != "0" {
			out += " · " + n + " " + c.word
		}
	}
	return out
}

func count(n, one, many string) string {
	if n == "1" {
		return "1 " + one
	}
	return n + " " + many
}
