//go:build unix

// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/desk"
)

// pollOnce is one idle poll: the tick, then the scan it starts.
func (h *deskHarness) pollOnce(after time.Duration) {
	h.t.Helper()
	h.clock.t = h.clock.t.Add(after)
	next, _ := h.m.Update(deskTickMsg{}) // its commands are a timer and the scan
	h.m = next.(deskModel)               //nolint:forcetypeassert // Update returns a deskModel
	h.m.View()
	h.scan()
	h.m.View()
}

// finished writes a run that ended ago before deskNow into done/.
func (h *deskHarness) finished(name string, ago time.Duration, rc int) {
	h.t.Helper()
	end := deskNow.Add(-ago)
	start, added := end.Add(-95*time.Second), end.Add(-20*time.Minute)
	meta, err := json.Marshal(desk.Meta{Kind: desk.KindScript, AddedAt: &added, StartedAt: &start, EndedAt: &end, ExitCode: &rc})
	if err != nil {
		h.t.Fatal(err)
	}
	for ext, body := range map[string][]byte{".sh": []byte(plainScript("finished " + name)), ".log": []byte("out\n"), ".meta.json": meta} {
		if err := os.WriteFile(filepath.Join(h.d.Path(), desk.DirDone, name+ext), body, 0o600); err != nil {
			h.t.Fatal(err)
		}
	}
}

// An idle desk used about 7% of a core because every tick and every scan laid
// the frame out again (#1803).
func TestDesk_UnchangedQueueDoesNotRedraw(t *testing.T) {
	h := newDeskHarness(t)
	h.clock.t = deskNow.Truncate(time.Minute)
	h.finished("01-ok", 3*time.Hour, 0)
	h.finished("02-bad", 5*time.Minute, 1) // its log tail is read on every scan
	h.drop("03-wait.sh", plainScript("waiting"))
	h.m.started = h.clock.t
	h.scan()
	h.m.View()
	drawn := h.m.drawn
	drawn.view.Content = "kept" // View must hand this back, not lay out again
	for range 59 {              // the rest of the minute
		h.pollOnce(time.Second)
		if h.m.drawn != drawn {
			t.Fatalf("redrew %s after the last change with nothing changed", h.clock.t.Sub(deskNow.Truncate(time.Minute)))
		}
	}
	if got := h.m.View().Content; got != "kept" {
		t.Errorf("View laid the unchanged frame out again:\n%s", got)
	}
}

// The scan that finds a change redraws at once.
func TestDesk_ChangedQueueRedrawsOnThatScan(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-first.sh", plainScript("first ask"))
	h.scan()
	h.m.View()

	h.drop("02-second.sh", plainScript("second ask"))
	h.scan()
	if v := h.m.View(); !strings.Contains(v.Content, "2 waiting") || !strings.Contains(v.WindowTitle, "2 waiting") {
		t.Errorf("a new ask is not on the frame after the scan that found it:\n%s", v.Content)
	}
	h.press("down")
	if got, want := h.m.View().Content, h.m.draw().Content; got != want {
		t.Errorf("a key left the old frame up:\n%s", got)
	}
}

// A scan can change what the frame shows while every row keeps its name and
// kind. Each such change redraws.
func TestDesk_ScanThatChangesOnlyContentsRedraws(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-same.sh", plainScript("first text"))
	h.scan()
	base := deskScanMsg{snap: h.m.snap, steps: h.m.frame.Steps, records: h.m.frame.Records, tails: h.m.frame.FailTails}
	replaced := *h.m.snap
	replaced.Pending = slices.Clone(replaced.Pending)
	replaced.Pending[0].Meta.SHA256 = strings.Repeat("ab", 32)
	for name, edit := range map[string]func(*deskScanMsg){
		"same name, other bytes": func(s *deskScanMsg) { s.snap = &replaced },
		"scan error":             func(s *deskScanMsg) { *s = deskScanMsg{err: errors.New("disk is gone")} },
		"steps": func(s *deskScanMsg) {
			s.steps = map[string][]desk.StepStatus{"01-same": {{State: desk.StepRunning}}}
		},
		"records":   func(s *deskScanMsg) { s.records = map[string][]byte{"01-same": []byte("x")} },
		"fail tail": func(s *deskScanMsg) { s.tails = map[string][]string{"01-same": {"x"}} },
	} {
		t.Run(name, func(t *testing.T) {
			m := h.m
			m.drawn = &deskDrawn{}
			m.View()
			same, _ := m.Update(base)
			if same.(deskModel).drawn != m.drawn { //nolint:forcetypeassert // Update returns a deskModel
				t.Fatal("an unchanged scan redrew")
			}
			msg := base
			edit(&msg)
			next, _ := m.Update(msg)
			n := next.(deskModel) //nolint:forcetypeassert // Update returns a deskModel
			if n.drawn == m.drawn {
				t.Fatal("the old frame was kept")
			}
			view := n.View().Content
			if name == "same name, other bytes" && !strings.Contains(view, "abababababab") {
				t.Errorf("the new sha256 is not on the frame:\n%s", view)
			}
			if name == "scan error" && !strings.Contains(view, "disk is gone") {
				t.Errorf("the scan error is not on the frame:\n%s", view)
			}
		})
	}
}

// The wall clock can jump by whole hours, as after a sleep.
func TestDesk_ClockJumpRedraws(t *testing.T) {
	for _, jump := range []time.Duration{time.Hour, -time.Hour} {
		h := newDeskHarness(t)
		h.m.View()
		drawn := h.m.drawn
		h.pollOnce(jump)
		if h.m.drawn == drawn {
			t.Errorf("the frame was kept across a jump of %s", jump)
		}
	}
}

// Every second a running item's clock moves, so its frame does too.
func TestDesk_RunningItemRedrawsEveryTick(t *testing.T) {
	h := newDeskHarness(t)
	h.drop("01-run.sh", plainScript("run me"))
	h.scan()
	h.press("y")
	if n := len(h.m.snap.Running); n != 1 {
		t.Fatalf("%d running, want 1", n)
	}
	for range 3 {
		h.m.View()
		drawn := h.m.drawn
		h.pollOnce(time.Second)
		if h.m.drawn == drawn {
			t.Fatal("the frame of a running item was kept across a tick")
		}
	}
}

// As time passes over an unchanged queue, the kept frame is the one drawn at
// drawn.at, redrawn by the first tick of each new minute, and a row that ages
// out of the queue leaves the frame on the scan that drops it.
func TestDesk_KeptFrameIsAtMostAMinuteOld(t *testing.T) {
	for name, keys := range map[string][]string{"dashboard": nil, "history": {"h"}, "timeline": {"t"}, "script": {"v"}} {
		t.Run(name, func(t *testing.T) {
			h := newDeskHarness(t)
			h.m.started = h.clock.t.Add(-17 * time.Second)
			h.finished("01-old", 47*time.Hour+50*time.Minute+7*time.Second, 0)
			h.finished("02-hours", 90*time.Minute+23*time.Second, 1)
			h.finished("03-recent", 27*time.Minute+41*time.Second, 1) // leaves the queue at 30m
			h.drop("04-wait.sh", plainScript("waiting"))
			h.scan()
			h.press(keys...)
			rows, kept := len(h.m.rows), 0
			for i := range 160 {
				h.m.View()
				drawn := h.m.drawn
				h.pollOnce(11 * time.Second)
				if h.m.drawn == drawn {
					kept++
				}
				asOf := h.m
				asOf.now = func() time.Time { return h.m.drawn.at }
				if h.clock.t.Minute() != h.m.drawn.at.Minute() || h.clock.t.Sub(h.m.drawn.at) >= time.Minute {
					t.Fatalf("step %d: the frame of %s is still up at %s", i, h.m.drawn.at, h.clock.t)
				}
				if got, want := h.m.View().Content, asOf.draw().Content; got != want {
					t.Fatalf("step %d: the kept frame is not the model's:\n%s\nwant:\n%s", i, got, want)
				}
			}
			if kept == 0 {
				t.Error("no frame was ever kept")
			}
			if len(h.m.rows) != rows-1 {
				t.Errorf("%d queue rows at the end, want %d: the run that aged out is the case under test", len(h.m.rows), rows-1)
			}
		})
	}
}
