// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package runview

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

const chartLens = `format = "json"
layout = "flow"
[json]
action = "action"
exit = "exit"
[[step]]
id = "test"
label = "Run tests"
check = "tests pass?"
retry = 2
[[step]]
id = "ship"
[[counter]]
field = "tokens"
[[counter]]
field = "req"
label = "requests"
rate = true
`

func TestLens_ChartKeys(t *testing.T) {
	l, err := ParseLens("app", []byte(chartLens))
	if err != nil {
		t.Fatal(err)
	}
	if l.Layout() != LayoutFlow {
		t.Errorf("layout = %q", l.Layout())
	}
	if d := l.Steps()[0]; d.Label != "Run tests" || d.Check != "tests pass?" || d.Retry != 2 {
		t.Errorf("step = %+v", d)
	}
	want := []Counter{{Field: "tokens", Label: "tokens"}, {Field: "req", Label: "requests", Rate: true}}
	if got := l.Counters(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("counters = %+v, want %+v", got, want)
	}
	blank, err := ParseLens("app", []byte("format = \"json\"\n[[step]]\nid = \"a\"\nlabel = \"  \"\ncheck = \"  \"\nretry = 1\n"))
	if err != nil || blank.Steps()[0].Label != "" || blank.Steps()[0].Check != "ok?" {
		t.Errorf("blank label and check: %+v, %v", blank, err)
	}
	for body, wantErr := range map[string]string{
		"layout = \"grid\"":                                  `layout "grid"`,
		"[[step]]\nid = \"a\"\nretry = 0":                    "retry 0",
		"[[step]]\nid = \"a\"\nretry = 100":                  "retry 100",
		"[[step]]\nid = \"a\"\ncheck = \"ok?\"":              "check needs retry",
		"[[counter]]\nlabel = \"x\"":                         "field is missing",
		"[[counter]]\nfield = \"@action\"":                   "reserved",
		"[[counter]]\nfield=\"a\"\n[[counter]]\nfield=\"a\"": "listed twice",
		"[[counter]]\nname = \"a\"":                          "the keys in [[counter]]",
		strings.Repeat("[[counter]]\nfield=\"a\"\n", 9):      "more than 8",
	} {
		if _, err := ParseLens("app", []byte("format = \"json\"\n"+body)); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%q: err = %v, want %q", body, err, wantErr)
		}
	}
}

func TestFold_CountsTries(t *testing.T) {
	l, err := ParseLens("app", []byte(chartLens))
	if err != nil {
		t.Fatal(err)
	}
	ev := func(step string, a Action) Event {
		return Event{Name: "x", Step: step, Fields: []Field{{Key: LensActionField, Value: string(a)}}}
	}
	events := []Event{ev("test", ActionStart), ev("test", ActionFail), ev("test", ActionStart), ev("test", ActionClose), ev("ship", ActionStart), ev("", ActionEnd)}
	s := Fold(l.Spec(), l.Steps(), events)
	if s.Steps[0].Tries != 2 || s.Steps[1].Tries != 1 || s.Steps[0].Title() != "Run tests" || s.Steps[1].Title() != "ship" {
		t.Errorf("steps = %+v", s.Steps)
	}
	// The app starting again in the same log is a new run, not a retry.
	s = Fold(l.Spec(), l.Steps(), append(events, ev("test", ActionStart)))
	if s.Steps[0].Tries != 1 || s.Steps[1].Tries != 0 {
		t.Errorf("after a new run began: %+v", s.Steps)
	}
}

func TestCountTotals(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ev := func(sec int, req string) Event {
		return Event{Time: at.Add(time.Duration(sec) * time.Second), Fields: []Field{{Key: "req", Value: req}}}
	}
	cs := []Counter{{Field: "req", Rate: true}, {Field: "none"}}
	events := []Event{ev(0, "3"), ev(30, "5"), ev(60, "-1"), ev(60, "1.5"), ev(60, "x")}
	got := CountTotals(cs, events, time.Time{})
	if got[0].Total != 8 || got[0].Events != 2 || got[0].PerMinute != 8 || got[1].Events != 0 {
		t.Errorf("totals = %+v", got)
	}
	if got := CountTotals(cs, events, at.Add(2*time.Minute)); got[0].PerMinute != 4 {
		t.Errorf("rate up to now = %v, want 4", got[0].PerMinute)
	}
	// A second run in the same log is counted on its own.
	mark := func(e Event, a Action) Event {
		e.Fields = append(e.Fields, Field{Key: LensActionField, Value: string(a)})
		return e
	}
	two := append(events, mark(ev(60, "x"), ActionEnd), mark(ev(90000, "1"), ActionStart), ev(90060, "9"))
	if got := CountTotals(cs, two, time.Time{}); got[0].Total != 10 || got[0].PerMinute != 10 {
		t.Errorf("a second run's totals = %+v", got[0])
	}
	big := strconv.FormatInt(math.MaxInt64, 10)
	if got := CountTotals(cs, []Event{ev(0, big), ev(0, big)}, time.Time{}); got[0].Total != math.MaxInt64 || got[0].PerMinute != 0 {
		t.Errorf("overflow = %+v", got[0])
	}
}
