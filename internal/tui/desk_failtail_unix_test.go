//go:build unix

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// writeDone puts a finished item's files in done/.
func writeDone(t *testing.T, h *deskHarness, files map[string]string) {
	t.Helper()
	done := filepath.Join(h.d.Path(), desk.DirDone)
	for name, body := range files {
		p := filepath.Join(done, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A failed script's focus panel shows the last lines of its log, as inert as
// the log view shows them, and keeps the log hint (#1484).
func TestDesk_FailedScriptFocusShowsLogTail(t *testing.T) {
	h := newDeskHarness(t)
	log := "start\n" + termsafetest.Hostile("payload") + "\n\x1b[31merror: CHANGELOG.md has no 0.69.0 section\x1b[0m\nEXIT=1\n"
	writeDone(t, h, map[string]string{
		"03-fail-step.sh":  plainScript("Check the release notes"),
		"03-fail-step.log": log,
	})
	h.scan()
	h.selectItem("03-fail-step")
	view := h.m.View().Content
	termsafetest.AssertInert(t, "focus panel", view)
	got := ansi.Strip(view)
	for _, want := range []string{"log · its last lines", "payload", "error: CHANGELOG.md has no 0.69.0 section", "l to view the log"} {
		if !strings.Contains(got, want) {
			t.Errorf("focus panel lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "EXIT=1") {
		t.Errorf("the runner's EXIT= line is shown:\n%s", got)
	}
}

// A failed batch's focus panel names the failed step above its log's tail.
func TestDesk_FailedBatchFocusNamesFailedStep(t *testing.T) {
	h := newDeskHarness(t)
	status := "id\tstate\trc\tstart\tend\tdeps\n" +
		"build\tok\t0\t1\t2\t-\n" +
		"test\tfailed\t3\t2\t3\tbuild\n" +
		"ship\tskipped\t-\t-\t-\ttest\n"
	writeDone(t, h, map[string]string{
		"09-broken.manifest":     "# WHAT: Checks with a failing test\n# WHY: a test\nbuild -- true\ntest build -- exit 3\nship test -- true\n",
		"09-broken.log":          "[test] \x1b]0;title\x07FAIL: TestThing\nEXIT=1\n",
		"09-broken.d/status.tsv": status,
	})
	h.scan()
	h.selectItem("09-broken")
	view := h.m.View().Content
	termsafetest.AssertInert(t, "focus panel", view)
	got := ansi.Strip(view)
	for _, want := range []string{"failed step test", "FAIL: TestThing", "l to view the log"} {
		if !strings.Contains(got, want) {
			t.Errorf("focus panel lacks %q:\n%s", want, got)
		}
	}
}

// failTail drops blank lines and the EXIT= trailer and keeps the last n.
func TestFailTail(t *testing.T) {
	// The EXIT= line need not be last: a leftover process may write after it.
	got := failTail("a\n\nb\r\nc\nEXIT=2\n\x1b[1md\x1b[0m\n\n", 2)
	if strings.Join(got, "|") != "c|d" {
		t.Errorf("failTail = %q, want [c d]", got)
	}
	if got := failTail("", 3); len(got) != 0 {
		t.Errorf("failTail of an empty log = %q", got)
	}
}

// eightLineTail is a failed run's sanitized log tail, as FailTails holds it.
func eightLineTail() []string {
	var tail []string
	for i := 1; i <= 8; i++ {
		tail = append(tail, fmt.Sprintf("tail line %d", i))
	}
	return tail
}

// failLines fills each room size as the script preview would: one line
// shows the error (or a batch's step), a full room adds a heading or the
// step, the log's lines and the hint, and no tail falls back to the hint.
func TestDeskFrame_FailLinesByRoom(t *testing.T) {
	st := theme.Default().Styles()
	script := item("12-canary-probe", desk.KindScript, desk.StateDone)
	batch := item("16-nightly-batch", desk.KindBatch, desk.StateDone)
	failedSteps := []desk.StepStatus{{ID: "build", State: desk.StepOK}, {ID: "test", State: desk.StepFailed}}
	cases := []struct {
		name  string
		it    desk.Item
		tails map[string][]string
		steps map[string][]desk.StepStatus
		body  int
		want  []string
	}{
		{"script one line", script, map[string][]string{script.Name: eightLineTail()}, nil, 1,
			[]string{"┆ tail line 8"}},
		{"script full", script, map[string][]string{script.Name: eightLineTail()}, nil, deskFocusBody,
			[]string{"┆ log · its last lines", "┆ tail line 6", "┆ tail line 7", "┆ tail line 8", "┆ l to view the log"}},
		{"script no tail", script, nil, nil, deskFocusBody,
			[]string{"┆ l to view the log"}},
		{"batch one line", batch, map[string][]string{batch.Name: eightLineTail()}, map[string][]desk.StepStatus{batch.Name: failedSteps}, 1,
			[]string{"┆ failed step test"}},
		{"batch full", batch, map[string][]string{batch.Name: eightLineTail()}, map[string][]desk.StepStatus{batch.Name: failedSteps}, deskFocusBody,
			[]string{"┆ failed step test", "┆ tail line 6", "┆ tail line 7", "┆ tail line 8", "┆ l to view the log"}},
		{"batch no status", batch, map[string][]string{batch.Name: eightLineTail()}, nil, deskFocusBody,
			[]string{"┆ log · its last lines", "┆ tail line 6", "┆ tail line 7", "┆ tail line 8", "┆ l to view the log"}},
		{"batch step no tail", batch, nil, map[string][]desk.StepStatus{batch.Name: failedSteps}, deskFocusBody,
			[]string{"┆ failed step test", "┆ l to view the log"}},
		// Below deskScriptMin the room is one line, whatever body is.
		{"script body 2", script, map[string][]string{script.Name: eightLineTail()}, nil, 2,
			[]string{"┆ tail line 8"}},
		{"batch body 2", batch, map[string][]string{batch.Name: eightLineTail()}, map[string][]desk.StepStatus{batch.Name: failedSteps}, 2,
			[]string{"┆ failed step test"}},
		{"script body 2 no tail", script, nil, nil, 2,
			[]string{"┆ l to view the log"}},
	}
	for _, c := range cases {
		f := deskFrame{opts: DeskFrameOptions{FailTails: c.tails, Steps: c.steps}}
		var got []string
		for _, l := range f.failLines(st, 100, c.it, c.body) {
			got = append(got, ansi.Strip(l))
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: got\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
		room := 1
		if c.body >= deskScriptMin {
			room = c.body + 2
		}
		if len(got) > room {
			t.Errorf("%s: %d lines in a room of %d", c.name, len(got), room)
		}
	}
}

// With the cursor on a failed run, a busy frame still fits every window,
// and its focus panel shows the log's last line whenever it shows a
// preview at all.
func TestDeskFrame_FailedRunFitsTheWindow(t *testing.T) {
	previews, batchTails := 0, 0
	for _, kind := range []desk.Kind{desk.KindScript, desk.KindBatch} {
		for _, w := range []int{66, 120} {
			for _, h := range []int{12, 24, 40} {
				snap, opts := busySnapshot()
				name := "12-canary-probe"
				opts.FailTails = map[string][]string{name: eightLineTail()}
				if kind == desk.KindBatch {
					for i := range snap.Done {
						if snap.Done[i].Name == name {
							snap.Done[i].Kind = desk.KindBatch
						}
					}
					opts.Steps = map[string][]desk.StepStatus{name: {{ID: "test", State: desk.StepFailed}}}
				}
				rows := deskRows(snap, deskNow)
				cursor := -1
				for i, r := range rows {
					if r.item.Name == name {
						cursor = i
					}
				}
				if cursor < 0 {
					t.Fatalf("%s is not in the queue", name)
				}
				raw := deskFrame{snap: snap, width: w, height: h, now: deskNow, opts: opts, cursor: cursor}.render()
				lines := strings.Split(raw, "\n")
				if len(lines) != h {
					t.Errorf("%s %dx%d: %d lines", kind, w, h, len(lines))
				}
				for i, l := range lines {
					if got := ansi.StringWidth(l); got > w {
						t.Errorf("%s %dx%d: line %d is %d cells: %q", kind, w, h, i, got, ansi.Strip(l))
					}
				}
				focus := strings.Join(focusText(raw), "\n")
				if !strings.Contains(focus, "┆") {
					continue
				}
				previews++
				want := []string{"tail line 8"}
				if kind == desk.KindBatch {
					// The step always shows; the log's last line too once
					// the room is more than one line.
					want = []string{"failed step test"}
					if strings.Count(focus, "┆") > 1 {
						want = append(want, "tail line 8")
						batchTails++
					}
				}
				for _, s := range want {
					if !strings.Contains(focus, s) {
						t.Errorf("%s %dx%d: focus panel lacks %q:\n%s", kind, w, h, s, focus)
					}
				}
			}
		}
	}
	if previews == 0 {
		t.Error("no window showed the failure preview")
	}
	if batchTails == 0 {
		t.Error("no window showed a batch's log tail under its failed step")
	}
}

// failReader serves fixed logs and statuses and counts the reads.
type failReader struct {
	logs  map[string]string
	cut   bool
	reads []string
}

func (r *failReader) LogTail(name string, _ int64) ([]byte, bool, error) {
	r.reads = append(r.reads, name)
	l, ok := r.logs[name]
	if !ok {
		return nil, false, desk.ErrNotFound
	}
	return []byte(l), r.cut, nil
}

func (r *failReader) BatchStatus(string) ([]desk.StepStatus, error) {
	return nil, desk.ErrNotFound
}

// LoadDeskFailures reads only the failed runs deskRows lists: none past
// deskRecentMax, none older than deskRecentDone. A batch with no
// status.tsv still gets its log tail, and a cut tail loses its partial
// first line.
func TestLoadDeskFailures_ReadsOnlyListedFailures(t *testing.T) {
	var done []desk.Item
	for i := range 5 {
		it := item(fmt.Sprintf("%02d-fail", 10+i), desk.KindBatch, desk.StateDone)
		it.Ended, it.ExitCode = ago(time.Duration(i+1)*time.Minute), rcPtr(1)
		done = append(done, it)
	}
	snap := &desk.Snapshot{Dir: "/d", Taken: deskNow, Done: done}
	r := &failReader{logs: map[string]string{}, cut: true}
	for _, it := range done {
		r.logs[it.Name] = "rtial line\nwhole line\nEXIT=1\n"
	}
	tails, steps := LoadDeskFailures(r, snap, deskNow)
	if len(r.reads) != deskRecentMax {
		t.Errorf("read %d logs (%v), want %d", len(r.reads), r.reads, deskRecentMax)
	}
	if len(steps) != 0 {
		t.Errorf("steps = %v with no status.tsv", steps)
	}
	if got := tails[done[0].Name]; strings.Join(got, "|") != "whole line" {
		t.Errorf("tail = %q, want the partial first line dropped", got)
	}
	old := done[0]
	old.Ended = deskNow.Add(-deskRecentDone - time.Minute)
	r = &failReader{logs: map[string]string{old.Name: "x\n"}}
	if tails, _ := LoadDeskFailures(r, &desk.Snapshot{Done: []desk.Item{old}}, deskNow); len(tails) != 0 || len(r.reads) != 0 {
		t.Errorf("an old failure was read: tails %v, reads %v", tails, r.reads)
	}
}

// A cut tail drops its partial first line, unless that line is all there is
// (one line longer than the read, alone or before the EXIT= line): then its
// end is kept, marked, so the error at the end of that line still shows
// (#1589).
func TestCutTail(t *testing.T) {
	cases := []struct {
		name, text string
		cut        bool
		want       []string
	}{
		{"not cut", "first\nsecond\nEXIT=1\n", false, []string{"first", "second"}},
		{"cut drops the partial line", "rtial\nwhole\nEXIT=1\n", true, []string{"whole"}},
		{"one giant line", "end of a giant line: error", true, []string{failCutMark + "end of a giant line: error"}},
		{"giant line then EXIT", "end of a giant line: error\nEXIT=1\n", true, []string{failCutMark + "end of a giant line: error"}},
		{"cut and blank", "   \n\nEXIT=1\n", true, nil},
		{"cut and empty", "", true, nil},
	}
	for _, c := range cases {
		if got := cutTail(c.text, c.cut); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: cutTail = %q, want %q", c.name, got, c.want)
		}
	}
	// A hostile partial line stays as inert as any other tail line, as the
	// panel draws it: failCut swaps the NUL cut marker for its glyph.
	got := cutTail(termsafetest.Hostile("payload"), true)
	if len(got) != 1 || !strings.HasPrefix(got[0], failCutMark) {
		t.Fatalf("hostile cut tail = %q, want one marked line", got)
	}
	var shown []string
	for _, l := range got {
		shown = append(shown, failCut(l, 1000))
	}
	termsafetest.AssertInert(t, "cut tail", strings.Join(shown, "\n"))
}

// The panel shows a cut line's end, where its error is, and any other line's
// start (#1589).
func TestFailCut(t *testing.T) {
	long := strings.Repeat("x", 50) + " error: at the end"
	if got, want := failCut(failCutMark+long, 20), "…"+long[len(long)-19:]; got != want || ansi.StringWidth(got) != 20 {
		t.Errorf("failCut of a marked line = %q (%d cells)", got, ansi.StringWidth(got))
	}
	if got := failCut(long, 20); !strings.HasPrefix(got, "xxxx") || ansi.StringWidth(got) != 20 {
		t.Errorf("failCut of a plain line = %q", got)
	}
	if got := failCut(failCutMark+"short", 20); got != "…short" {
		t.Errorf("failCut of a short marked line = %q", got)
	}
	// A real log line that starts with the glyph is not a cut one: its
	// start is shown, as any other line's is (CAM-2520).
	glyph := "…" + long
	if got := failCut(glyph, 20); !strings.HasPrefix(got, "…xxx") || ansi.StringWidth(got) != 20 {
		t.Errorf("failCut of a line that starts with the glyph = %q", got)
	}
}

// A real log line that starts with "…" and runs past the panel is shown
// from its start, as any other line is; only a cut line, marked by
// cutTail, is shown from its end (CAM-2520).
func TestDeskFrame_FailLinesGlyphLineShowsItsStart(t *testing.T) {
	st := theme.Default().Styles()
	it := item("12-canary-probe", desk.KindScript, desk.StateDone)
	line := "…genuine start " + strings.Repeat("x", 200) + " error: at the end"
	for _, c := range []struct {
		name, tail, want string
	}{
		{"glyph line", line, "┆ …genuine start xxx"},
		{"cut line", failCutMark + line, "┆ …xxx"},
	} {
		f := deskFrame{opts: DeskFrameOptions{FailTails: map[string][]string{it.Name: {c.tail}}}}
		got := f.failLines(st, 100, it, 1)
		if len(got) != 1 || !strings.HasPrefix(ansi.Strip(got[0]), c.want) {
			t.Errorf("%s: got %q, want it to start %q", c.name, got, c.want)
		}
		if strings.Contains(strings.Join(got, ""), failCutMark) {
			t.Errorf("%s: the cut marker reached the panel: %q", c.name, got)
		}
	}
}

// LoadDeskFailures keeps the end of a cut log's only line.
func TestLoadDeskFailures_KeepsAGiantLastLine(t *testing.T) {
	it := item("10-giant", desk.KindScript, desk.StateDone)
	it.Ended, it.ExitCode = ago(time.Minute), rcPtr(1)
	r := &failReader{logs: map[string]string{it.Name: "ne: boom\nEXIT=1\n"}, cut: true}
	tails, _ := LoadDeskFailures(r, &desk.Snapshot{Done: []desk.Item{it}}, deskNow)
	if got := strings.Join(tails[it.Name], "|"); got != failCutMark+"ne: boom" {
		t.Errorf("tail = %q, want the cut line's end", got)
	}
}
