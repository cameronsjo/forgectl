//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
	"github.com/cameronsjo/forgectl/internal/surface/ready"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

func pressed(calls string) bool { return strings.Contains(calls, "keys ") }

// TestSurfaceKeysPressesOneKeyAtAQuestion runs the command whole: a worker
// blocked at a question gets exactly the one key.
func TestSurfaceKeysPressesOneKeyAtAQuestion(t *testing.T) {
	f := newHcVerbFixture(t)
	f.reports(hcadapter.StatusBlocked)
	f.shows("claude-question-tabs", true, true)
	out, calls, err := f.run(newSurfaceKeysCmd, "w", "tab", "--json")
	if err != nil {
		t.Fatalf("keys: %v\n%s", err, out)
	}
	var res keysResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res != (keysResult{Name: "w", Harness: "claude", Key: "tab", Outcome: keysPressed}) {
		t.Errorf("result = %+v", res)
	}
	if strings.Count(calls, "keys ") != 1 || !strings.HasSuffix(calls, "keys --json -- t8 tab\n") {
		t.Errorf("hc calls:\n%s", calls)
	}
	if strings.Contains(calls, "send ") {
		t.Errorf("text was sent:\n%s", calls)
	}
}

// TestSurfaceKeysRefusesEveryOtherScreen: over every captured Claude screen
// but an untouched question, no key reaches hc, even while hc reports the
// worker blocked. The permission, trust, plan and MCP dialogs are named.
func TestSurfaceKeysRefusesEveryOtherScreen(t *testing.T) {
	f := newHcVerbFixture(t)
	f.reports(hcadapter.StatusBlocked)
	named := map[string]string{
		"claude-permission-prompt":                  "permission prompt",
		"claude-permission-prompt-lowercase":        "permission prompt",
		"claude-permission-prompt-tab-first":        "permission prompt",
		"claude-permission-prompt-quoting-question": "permission prompt",
		"claude-trust-dialog":                       "folder-trust dialog",
		"claude-trust-dialog-short":                 "folder-trust dialog",
		"claude-plan-approval":                      "plan-approval dialog",
	}
	files, err := filepath.Glob(filepath.Join("..", "surface", "ready", "testdata", "claude-*.screen"))
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".screen")
		if _, ok := ready.UntouchedQuestion("claude", hcFixture(name)); ok {
			continue
		}
		refused++
		f.shows(name, true, true)
		out, calls, err := f.run(newSurfaceKeysCmd, "w", "esc", "--json")
		if ExitCode(err) != exitFailed || !strings.Contains(out, `"outcome": "refused"`) || pressed(calls) {
			t.Errorf("%s: err %v, calls %q\n%s", name, err, calls, out)
		}
		if want := named[name]; want != "" && !strings.Contains(out, `"blocking": "`+want+`"`) {
			t.Errorf("%s: the refusal does not name the %s:\n%s", name, want, out)
		}
	}
	if refused < len(named)+5 {
		t.Errorf("only %d screens refused", refused)
	}
}

// TestSurfaceKeysNeedsTheBlockedStatus: a question on screen is not enough,
// since hc says what the program itself reports.
func TestSurfaceKeysNeedsTheBlockedStatus(t *testing.T) {
	f := newHcVerbFixture(t)
	f.shows("claude-question", true, true)
	for _, status := range []string{hcadapter.StatusIdle, hcadapter.StatusWorking, hcadapter.StatusDone, ""} {
		f.reports(status)
		if out, calls, err := f.run(newSurfaceKeysCmd, "w", "esc"); ExitCode(err) != exitFailed || pressed(calls) {
			t.Errorf("status %q: err %v, calls %q\n%s", status, err, calls, out)
		}
	}
}

// TestSurfaceKeysRefusesAnyOtherKey: a key outside the list is a usage error
// before hc is asked anything, and so is a worker not in the ledger.
func TestSurfaceKeysRefusesAnyOtherKey(t *testing.T) {
	f := newHcVerbFixture(t)
	f.reports(hcadapter.StatusBlocked)
	f.shows("claude-question", true, true)
	for _, args := range [][]string{{"w", "enter"}, {"w", "space"}, {"w", "1"}, {"w", "yes"}, {"w", "esc esc"}, {"w", "esc", "esc"}, {"stranger", "esc"}} {
		if out, calls, err := f.run(newSurfaceKeysCmd, args...); err == nil || calls != "" {
			t.Errorf("%q: err %v, calls %q\n%s", args, err, calls, out)
		} else if len(args) == 2 && ExitCode(err) != exitUsage {
			t.Errorf("%q: exit %d, want %d", args, ExitCode(err), exitUsage)
		}
	}
}

// TestPressKeyLocked pins the lock's part: a changed row and a busy lock
// send nothing, and an esc that may have arrived holds the lock, so a brief
// that follows does not double-press Escape.
func TestPressKeyLocked(t *testing.T) {
	question := hcadapter.Worker{Live: true, Status: hcadapter.StatusBlocked, Text: hcFixture("claude-question")}
	opened := worker.Row{Name: "w", Harness: "claude", StartedAt: time.Unix(100, 0)}
	for name, tc := range map[string]struct {
		key     hcadapter.Key
		row     worker.Row
		lockErr error
		sendErr error
		outcome string
		presses int
		held    time.Duration
	}{
		"esc":          {key: hcadapter.KeyEsc, row: opened, outcome: keysPressed, presses: 1, held: briefEscapeSpacing},
		"tab":          {key: hcadapter.KeyTab, row: opened, outcome: keysPressed, presses: 1},
		"esc unknown":  {key: hcadapter.KeyEsc, row: opened, sendErr: fmt.Errorf("%w: timeout", hcadapter.ErrSendFailed), outcome: keysUnconfirmed, presses: 1, held: briefEscapeSpacing},
		"esc refused":  {key: hcadapter.KeyEsc, row: opened, sendErr: fmt.Errorf("%w: gone", hcadapter.ErrSendRefused), outcome: keysRefused, presses: 1},
		"changed row":  {key: hcadapter.KeyEsc, row: worker.Row{Name: "w", Harness: "claude", StartedAt: time.Unix(200, 0)}, outcome: keysRefused},
		"lock is busy": {key: hcadapter.KeyEsc, row: opened, lockErr: worker.ErrBriefBusy, outcome: keysRefused},
	} {
		t.Run(name, func(t *testing.T) {
			presses, held, locked := 0, time.Duration(0), false
			lock := func(context.Context, string) (func(), worker.Row, error) {
				if tc.lockErr != nil {
					return nil, worker.Row{}, tc.lockErr
				}
				locked = true
				return func() { locked = false }, tc.row, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res := pressKeyLocked(ctx, lock, opened, tc.key, keysSteps{
				press: func(_ context.Context, allow func(hcadapter.Worker) error) error {
					if err := allow(question); err != nil {
						return errors.Join(hcadapter.ErrSendRefused, err)
					}
					presses++
					cancel() // the call ends as the key goes out
					return tc.sendErr
				},
				evaluate: func(string) ready.Verdict { return ready.Verdict{} },
				sleep: func(ctx context.Context, d time.Duration) error {
					if ctx.Err() != nil {
						t.Error("the hold was given a context that already ended, so it would not wait")
					}
					if !locked {
						t.Error("the hold ran without the lock")
					}
					held += d
					return nil
				},
			})
			if res.Outcome != tc.outcome || presses != tc.presses || held != tc.held || locked {
				t.Errorf("outcome %q presses %d held %s locked %v (%s), want %q %d %s", res.Outcome, presses, held, locked, res.Reason, tc.outcome, tc.presses, tc.held)
			}
		})
	}
}
