//go:build unix

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/ready"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// A worker whose program exited cleanly reads "finished" with its exit code,
// and every other ending reads gone exactly as before: same state, same exit
// code, no new fields. These tests pin that split on list, ready and wait.

func TestScreenOfWorkerSplitsCleanFinishFromGone(t *testing.T) {
	live := hcadapter.Worker{Live: true, Status: "idle", Text: "t"}
	if s, err := screenOfWorker(live, true); err != nil || s.Status != "idle" {
		t.Fatalf("live worker: %+v, %v", s, err)
	}
	clean := hcadapter.Worker{Live: false, Finished: true, ExitCode: 130}
	_, err := screenOfWorker(clean, true)
	code, ok := workerFinished(err)
	if !ok || code != 130 || !workerIsGone(err) {
		t.Fatalf("clean finish: err %v, finished %v code %d gone %v; want finished 130 and gone", err, ok, code, workerIsGone(err))
	}
	_, err = screenOfWorker(hcadapter.Worker{Live: false}, true)
	if _, ok := workerFinished(err); ok || !workerIsGone(err) {
		t.Fatalf("killed worker: err %v, want plain gone", err)
	}
	// surface read still shows the last screen of a finished worker.
	if s, err := screenOfWorker(hcadapter.Worker{Live: false, Finished: true, Text: "last"}, false); err != nil || s.Text != "last" {
		t.Fatalf("read of a finished worker: %+v, %v", s, err)
	}
}

// surface read --report on a finished worker: hc answers from history, which
// can be cut off, so a missing REPORT line on a partial read is no verdict.
func TestReportCutOffOnlyWhenMissingFromAPartialRead(t *testing.T) {
	for _, c := range []struct {
		found, complete, want bool
	}{
		{found: false, complete: false, want: true},
		{found: false, complete: true, want: false},
		{found: true, complete: false, want: false},
		{found: true, complete: true, want: false},
	} {
		if got := reportCutOff(c.found, c.complete); got != c.want {
			t.Errorf("reportCutOff(found=%v, complete=%v) = %v, want %v", c.found, c.complete, got, c.want)
		}
	}
}

// brief reads the screen after its status check; a worker that exited in
// between is gone, never a finished terminal's history judged as a prompt.
func TestLiveScreenTextRefusesAFinishedWorker(t *testing.T) {
	if text, err := liveScreenText(hcadapter.Worker{Live: true, Text: "> "}, nil); err != nil || text != "> " {
		t.Fatalf("live worker: %q, %v", text, err)
	}
	if _, err := liveScreenText(hcadapter.Worker{Live: false, Finished: true, Text: "> "}, nil); !workerIsGone(err) {
		t.Fatalf("finished worker: err %v, want gone", err)
	}
	boom := errors.New("boom")
	if _, err := liveScreenText(hcadapter.Worker{}, boom); !errors.Is(err, boom) {
		t.Fatalf("read error: %v, want it passed through", err)
	}
}

func TestWaitReadyAndWaitSettledReturnAtOnceForAFinishedWorker(t *testing.T) {
	ctx := context.Background()
	zero := 0
	for _, c := range []struct {
		name     string
		err      error
		finished bool
	}{
		{"clean", &hcadapter.FinishedError{ExitCode: 0}, true},
		{"killed", fmt.Errorf("%w: its program has exited", hcadapter.ErrWorkerGone), false},
	} {
		t.Run("ready "+c.name, func(t *testing.T) {
			l, calls := scriptedLoop([]func() (ready.Screen, error){failRead(c.err)}, byText, 30*time.Minute)
			r := waitReady(ctx, l)
			if *calls != 1 || r.State != readyStateGone || r.WaitedMS != 0 {
				t.Fatalf("result %+v after %d reads, want gone on the first read", r, *calls)
			}
			if r.Finished != c.finished || (c.finished && (r.ExitCode == nil || *r.ExitCode != zero)) || (!c.finished && r.ExitCode != nil) {
				t.Fatalf("finished %v exit %v for %s", r.Finished, r.ExitCode, c.name)
			}
			if c.finished && !strings.Contains(r.Reason, "the worker has finished (exit 0); start a new one to send more work") {
				t.Fatalf("reason %q", r.Reason)
			}
		})
		t.Run("wait "+c.name, func(t *testing.T) {
			l, calls := scriptedWait([]ready.Screen{{}}, map[int]error{0: c.err}, "")
			r := waitSettled(ctx, l)
			if *calls != 1 || r.State != readyStateGone {
				t.Fatalf("result %+v after %d reads, want gone on the first read", r, *calls)
			}
			if r.Finished != c.finished || (c.finished && (r.ExitCode == nil || *r.ExitCode != zero)) || (!c.finished && r.ExitCode != nil) {
				t.Fatalf("finished %v exit %v for %s", r.Finished, r.ExitCode, c.name)
			}
			if c.finished && !strings.Contains(r.Reason, "the worker has finished (exit 0)") {
				t.Fatalf("reason %q", r.Reason)
			}
		})
	}
}

// TestReportFinishedKeepsStateAndExitCode: ready and wait add the fields and
// say the new words, with the state still gone and the exit code still 1.
func TestReportFinishedKeepsStateAndExitCode(t *testing.T) {
	zero := 0
	reportReadyCmd := newSurfaceReadyCmd(module.Deps{Runner: &exec.FakeRunner{}})
	reportWaitCmd := newSurfaceWaitCmd(module.Deps{Runner: &exec.FakeRunner{}})
	type outcome struct {
		name string
		run  func(asJSON bool) (string, error)
	}
	rr := readyResult{Name: "w", Harness: "claude", State: readyStateGone, Reason: finishedReason(0), Finished: true, ExitCode: &zero}
	wr := waitResult{Name: "w", Harness: "claude", State: readyStateGone, Reason: finishedReason(0), Finished: true, ExitCode: &zero}
	for _, o := range []outcome{
		{"ready", func(j bool) (string, error) {
			var b bytes.Buffer
			reportReadyCmd.SetOut(&b)
			err := reportReady(reportReadyCmd, rr, j)
			return b.String(), err
		}},
		{"wait", func(j bool) (string, error) {
			var b bytes.Buffer
			reportWaitCmd.SetOut(&b)
			err := reportWait(reportWaitCmd, wr, j)
			return b.String(), err
		}},
	} {
		t.Run(o.name+" json", func(t *testing.T) {
			out, err := o.run(true)
			var m map[string]any
			if jerr := json.Unmarshal([]byte(out), &m); jerr != nil {
				t.Fatalf("json: %v\n%s", jerr, out)
			}
			if m["state"] != "gone" || m["finished"] != true || m["exit_code"] != float64(0) {
				t.Fatalf("json = %v", m)
			}
			var silent *silentCodedError
			if ExitCode(err) != 1 || !errors.As(err, &silent) {
				t.Fatalf("err %v (exit %d), want silent exit 1", err, ExitCode(err))
			}
		})
		t.Run(o.name+" plain", func(t *testing.T) {
			_, err := o.run(false)
			if ExitCode(err) != 1 || err == nil || !strings.Contains(err.Error(), "the worker has finished (exit 0); start a new one to send more work") {
				t.Fatalf("err %v (exit %d)", err, ExitCode(err))
			}
		})
	}
	t.Run("a worker that is gone without a clean finish adds no fields", func(t *testing.T) {
		var b bytes.Buffer
		reportReadyCmd.SetOut(&b)
		_ = reportReady(reportReadyCmd, readyResult{Name: "w", State: readyStateGone, Reason: "x"}, true)
		if strings.Contains(b.String(), "finished") || strings.Contains(b.String(), "exit_code") {
			t.Fatalf("plain gone grew fields: %s", b.String())
		}
	})
}

func TestListFinishedWorker(t *testing.T) {
	ctx := context.Background()
	const top = "/r"
	listed := map[string]bool{worker.WorktreePath(top, "w"): true}
	now := time.Unix(1e9, 0)
	cases := []struct {
		name         string
		probe        backend.ProbeResult
		wantFinished bool
		wantCode     int
	}{
		{"exit 0", backend.NewProbeFinished(0), true, 0},
		{"exit 130", backend.NewProbeFinished(130), true, 130},
		{"killed, exit 1 or a signal, or gone from hc", backend.NewProbeGone(), false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			row := reconcileRow(ctx, fakeProber{c.probe}, launchedRow(t), top, listed, now)
			// State and orphan never change: --orphans still lists the row.
			if row.State != workerGone || !row.Orphan {
				t.Fatalf("state %q orphan %v, want gone and orphan", row.State, row.Orphan)
			}
			if row.Finished != c.wantFinished || (row.ExitCode != nil) != c.wantFinished {
				t.Fatalf("finished %v exit %v", row.Finished, row.ExitCode)
			}
			if c.wantFinished && *row.ExitCode != c.wantCode {
				t.Fatalf("exit %d, want %d", *row.ExitCode, c.wantCode)
			}

			// Plain text.
			var b bytes.Buffer
			cmd := newSurfaceListCmd(module.Deps{Runner: &exec.FakeRunner{}})
			cmd.SetOut(&b)
			if err := reportList(cmd, listResult{Workers: []listRow{row}}, false); err != nil {
				t.Fatal(err)
			}
			plain := b.String()
			if c.wantFinished {
				if !strings.Contains(plain, "finished") || !strings.Contains(plain, "orphan finished; close it with `forgectl surface close ") {
					t.Fatalf("plain list:\n%s", plain)
				}
			} else if strings.Contains(plain, "finished") {
				t.Fatalf("a gone worker reads finished:\n%s", plain)
			}

			// JSON keeps state gone.
			b.Reset()
			if err := reportList(cmd, listResult{Workers: []listRow{row}}, true); err != nil {
				t.Fatal(err)
			}
			var got struct {
				Workers []map[string]any `json:"workers"`
			}
			if err := json.Unmarshal(b.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			w := got.Workers[0]
			if w["state"] != "gone" || w["orphan"] != true {
				t.Fatalf("json row %v", w)
			}
			_, hasFinished := w["finished"]
			_, hasExit := w["exit_code"]
			if hasFinished != c.wantFinished || hasExit != c.wantFinished {
				t.Fatalf("json row %v: finished present %v, exit_code present %v, want %v", w, hasFinished, hasExit, c.wantFinished)
			}
			if c.wantFinished && (w["finished"] != true || w["exit_code"] != float64(c.wantCode)) {
				t.Fatalf("json row %v", w)
			}
		})
	}
}
