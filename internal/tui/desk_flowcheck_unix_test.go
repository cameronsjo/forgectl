// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/runview"
	"github.com/cameronsjo/forgectl/internal/theme"
)

const flowCheckLens = `format = "json"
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
field = "req"
label = "requests"
rate = true
[[counter]]
field = "tokens"
`

func flowCheckView(t *testing.T, log string, width int, opts RunWatchOptions) string {
	t.Helper()
	lens, err := runview.ParseLens("app", []byte(flowCheckLens))
	if err != nil {
		t.Fatal(err)
	}
	src, err := runview.NewReaderSource("stdin", strings.NewReader(log), lens, runview.LogKeys{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := src.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	opts.Poll, opts.Theme = time.Millisecond, theme.Default()
	w := newRunWatchModel(t.Context(), src, opts)
	next, _ := w.Update(tea.WindowSizeMsg{Width: width, Height: 40})
	w = driveWatch(t, next.(runWatchModel), w.Init()) //nolint:forcetypeassert // test
	return ansi.Strip(w.View().Content)
}

const flowCheckLog = `{"event":"go","step":"test","action":"start","time":"2026-12-01T00:00:00Z","req":10}
{"event":"bad","step":"test","action":"fail","time":"2026-12-01T00:00:30Z"}
{"event":"again","step":"test","action":"start","time":"2026-12-01T00:00:31Z","req":20}
{"event":"good","step":"test","action":"close","time":"2026-12-01T00:01:00Z"}
{"event":"bye","action":"end","exit":0,"time":"2026-12-01T00:02:00Z"}
`

func TestFlowchartDrawsTheRetryCheck(t *testing.T) {
	view := flowCheckView(t, flowCheckLog, 120, RunWatchOptions{LensLayout: true})
	for _, want := range []string{"Run tests", "✓ done 29s · try 2", "◆ tests pass? ─ no ─╮ retry 1 of 2", "│ yes", "◀──╯", "requests 30 (15/min)"} {
		if !strings.Contains(view, want) {
			t.Errorf("the flowchart is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "tokens") {
		t.Errorf("a counter the log never carries is shown:\n%s", view)
	}
	// The diamond, the yes branch and the arrow share a column, and the loop
	// closes under its corner.
	var diamond, yes string
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, "◆") {
			diamond = l
		}
		if strings.Contains(l, "│ yes") {
			yes = l
		}
	}
	col := func(l, s string) int { return ansi.StringWidth(l[:strings.Index(l, s)]) }
	if col(diamond, "◆") != col(yes, "│ yes") || col(diamond, "╮") != col(yes, "╯") {
		t.Errorf("the check's branches do not line up:\n%s\n%s", diamond, yes)
	}
}

func TestFlowchartRetryLimit(t *testing.T) {
	start := `{"event":"go","step":"test","action":"start"}` + "\n"
	for n, want := range map[int]string{0: "up to 2 retries", 1: "up to 2 retries", 3: "retry 2 of 2", 4: "retry 3, limit 2"} {
		if view := flowCheckView(t, strings.Repeat(start, n), 120, RunWatchOptions{LensLayout: true}); !strings.Contains(view, want) {
			t.Errorf("%d starts: missing %q:\n%s", n, want, view)
		}
	}
}

// At the narrowest side-by-side width the longest check still shows its
// limit, and a running step's marker its place.
func TestFlowCheckFitsBesideTheTimeline(t *testing.T) {
	s := runview.StepState{ID: "a", Label: strings.Repeat("l", 40), Check: strings.Repeat("c", 40), Retry: 2, Tries: 4, Status: runview.StepRunning, Start: time.Unix(0, 0)}
	lines, _ := flowchart(theme.Default().Styles(), runview.IconGlyphs, runview.RunState{Steps: []runview.StepState{s}}, nil, runview.Mark{}, time.Unix(754, 0), false)
	chart := make([]string, len(lines))
	for i, l := range lines {
		chart[i] = ansi.Strip(cut(l, flowSideBySide*3/5))
	}
	view := strings.Join(chart, "\n")
	for _, want := range []string{"retry 3, limit 2", "running 12m34s ← now"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q:\n%s", want, view)
		}
	}
}

func TestCounterLinesWrapAndRates(t *testing.T) {
	got := wrapParts([]string{"aaaa 1", "bbbb 2", "cccc 3"}, 15)
	if strings.Join(got, "|") != "aaaa 1 · bbbb 2|cccc 3" {
		t.Errorf("wrapParts = %q", got)
	}
	for r, want := range map[float64]string{0.02: "<0.1", 0.5: "0.5", 9.94: "9.9", 60.4: "60"} {
		if s := rateText(r); s != want {
			t.Errorf("rateText(%v) = %q, want %q", r, s, want)
		}
	}
}

// The lens's layout applies only when none was asked for, and the ASCII
// legend covers the check.
func TestFlowchartLensLayout(t *testing.T) {
	if view := flowCheckView(t, flowCheckLog, 120, RunWatchOptions{}); strings.Contains(view, "◆") {
		t.Errorf("--layout list drew the flowchart:\n%s", view)
	}
	view := flowCheckView(t, flowCheckLog, 60, RunWatchOptions{Flowchart: true, ASCII: true})
	if !strings.Contains(view, "? tests pass? - no -+") || !strings.Contains(view, "requests 30") {
		t.Errorf("the ASCII check is wrong:\n%s", view)
	}
	for _, g := range []string{"◆", "◀", "╯", "╮"} {
		if strings.Contains(view, g) {
			t.Errorf("--no-icons left %q", g)
		}
	}
}
