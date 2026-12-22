package cli

// Test plan for launchPicked's verification, ordering, and accounting
// (pr_pick.go's post-dispatch half — plan step 6).
//
//   [x] Combined: admit three of four, queue one, fail one launch after
//       preparation, dispatch two, make one exact dispatch gone. One wait and
//       one verification list; per-ref lines, the queue summary, and the
//       cleanup summary all land before the returned verification error; the
//       completion log carries verify=gone, gone=1 alongside the old counts.
//   [x] All dispatched reviews survive → verify=live, gone=0, nil error.
//   [x] Verification list error → verify=unknown, gone=0, non-zero error, and
//       NO ref is labeled gone.
//   [x] Canceled wait → same unknown shape, and no list is issued at all.
//   [x] --no-verify → no wait, no verification list, verify=skipped, and the
//       dispatch that would have been reported gone is not.
//
// Every row here runs with noVerify=false unless it is the --no-verify row
// itself: the point is to drive the real pr.Client.VerifyDispatched path, which
// needs a host double whose List answer changes once reviews exist (reviewLedger).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/sandbox"
)

// captureCompletionLog redirects the default slog handler for the duration of
// the test and returns a reader for launchPicked's completion record — the
// surface carrying the typed verify state and gone count.
func captureCompletionLog(t *testing.T) func(t *testing.T) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func(t *testing.T) map[string]any {
		t.Helper()
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				continue
			}
			if record["msg"] == "Successfully completed bulk launch." {
				return record
			}
		}
		t.Fatalf("no bulk-launch completion record in %q", buf.String())
		return nil
	}
}

func pickRefs(numbers ...int) []pr.PR {
	updated := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	out := make([]pr.PR, 0, len(numbers))
	for _, n := range numbers {
		out = append(out, pr.PR{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: n}, UpdatedAt: updated})
	}
	return out
}

// pickWindowName is the review name for the Nth ref pickRefs produces.
// Names are derived from a session's logical key (forgectl#218), so a
// test cannot spell one — it asks for it, exactly as production does.
func pickWindowName(t *testing.T, number int) string {
	t.Helper()
	name, err := pr.ReviewWindowName(pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: number})
	if err != nil {
		t.Fatalf("ReviewWindowName(#%d): %v", number, err)
	}
	return name
}

func emptyStore(t *testing.T) *pr.ReviewedStore {
	t.Helper()
	return pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json"))
}

func TestLaunchPicked_BulkOrderingAndAccounting(t *testing.T) {
	fakeClaudeBin(t)
	readLog := captureCompletionLog(t)

	ledger := newReviewLedger()
	// #2 never survives its own dispatch; #3's Start refuses
	// outright, leaving a prepared clean room behind.
	ledger.diesOnDispatch[pickWindowName(t, 2)] = true
	ledger.launchFails[pickWindowName(t, 3)] = true
	client := ledger.client(t, prepareRunner())

	cmd, out, errOut := newTestCmd()
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 3}}
	err := launchPicked(context.Background(), client, cfg, cmd, pickRefs(1, 2, 3, 4), emptyStore(t), false)
	if err == nil || !strings.Contains(err.Error(), "review stopped during startup") {
		t.Fatalf("error = %v, want the gone aggregate", err)
	}
	if got, want := err.Error(), "cameronsjo/forgectl#2"; !strings.Contains(got, want) {
		t.Errorf("error = %q, want it to name %s", got, want)
	}
	for _, absent := range []string{"cameronsjo/forgectl#1", "cameronsjo/forgectl#3", "cameronsjo/forgectl#4"} {
		if strings.Contains(err.Error(), absent) {
			t.Errorf("error = %q, must not name %s", err.Error(), absent)
		}
	}

	// One wait, one verification list. Admission lists the reviews TWICE
	// before any dispatch — once for the free-slot message, and once inside the
	// reservation hold that actually claims the slots. The second read is the
	// race-free one; the first only decides how many refs to attempt.
	if listCalls := ledger.calls("list"); listCalls != 3 {
		t.Errorf("List calls = %d, want 3 (admission + reservation + one verification sweep)", listCalls)
	}
	if startCalls := ledger.calls("start"); startCalls != 3 {
		t.Errorf("Start calls = %d, want 3 (one per prepared ref)", startCalls)
	}

	// Per-ref success lines survive, and #4 was not started rather than prepared.
	for _, n := range []int{1, 2} {
		want := fmt.Sprintf("launched clean-room review of cameronsjo/forgectl#%d", n)
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout = %q, want %q", out.String(), want)
		}
	}
	if strings.Contains(out.String(), "cameronsjo/forgectl#4") {
		t.Errorf("stdout = %q, a ref over the cap must not report a launch", out.String())
	}

	// Every summary precedes the returned error, which is the last thing to
	// happen. Assert their relative order on stderr.
	stderr := errOut.String()
	launchLine := strings.Index(stderr, "launch cameronsjo/forgectl#3 failed")
	overCapLine := strings.Index(stderr, "1 PR(s) not started, over the review cap")
	cleanupLine := strings.Index(stderr, "1 review(s) prepared but failed to launch")
	if launchLine < 0 || overCapLine < 0 || cleanupLine < 0 {
		t.Fatalf("stderr = %q, want per-ref failure, not-started, and cleanup summaries", stderr)
	}
	if launchLine >= overCapLine || overCapLine >= cleanupLine {
		t.Errorf("stderr = %q, want per-ref line, then not-started, then cleanup", stderr)
	}

	record := readLog(t)
	assertCompletion(t, record, map[string]any{
		"launched": 2.0, "prepareFailed": 0.0, "launchFailed": 1.0,
		"skipped": 0.0, "overCap": 1.0, "verify": "gone", "gone": 1.0,
	})
}

func TestLaunchPicked_AllDispatchesLive(t *testing.T) {
	fakeClaudeBin(t)
	readLog := captureCompletionLog(t)

	ledger := newReviewLedger()
	client := ledger.client(t, prepareRunner())

	cmd, _, _ := newTestCmd()
	if err := launchPicked(context.Background(), client, config.Config{}, cmd, pickRefs(1, 2), emptyStore(t), false); err != nil {
		t.Fatalf("launchPicked: %v", err)
	}
	if listCalls := ledger.calls("list"); listCalls != 3 {
		t.Errorf("List calls = %d, want 3 (admission + reservation + verification)", listCalls)
	}
	assertCompletion(t, readLog(t), map[string]any{"launched": 2.0, "verify": "live", "gone": 0.0})
}

func TestLaunchPicked_VerificationListErrorIsUnknown(t *testing.T) {
	fakeClaudeBin(t)
	readLog := captureCompletionLog(t)

	ledger := newReviewLedger()
	// Admission's list succeeds; the verification sweep's does not.
	// Admission and the reservation both list successfully; the verification
	// sweep — the third read — does not.
	ledger.listErr, ledger.listErrAfter = errHostExploded, 2
	client := ledger.client(t, prepareRunner())

	cmd, out, errOut := newTestCmd()
	err := launchPicked(context.Background(), client, config.Config{}, cmd, pickRefs(1, 2), emptyStore(t), false)
	if err == nil || !strings.Contains(err.Error(), "dispatch state is unknown") {
		t.Fatalf("error = %v, want the unknown wrapper", err)
	}
	// An unreadable host says nothing about any individual review. No ref may be
	// named as gone, on stderr or in the error.
	if strings.Contains(err.Error(), "disappeared during startup") {
		t.Errorf("error = %q, must not label any ref gone", err.Error())
	}
	if strings.Contains(errOut.String(), "disappeared") {
		t.Errorf("stderr = %q, must not label any ref gone", errOut.String())
	}
	// Per-ref accounting still landed before the failure.
	if !strings.Contains(out.String(), "launched clean-room review of cameronsjo/forgectl#1") {
		t.Errorf("stdout = %q, want the per-ref launch lines", out.String())
	}
	assertCompletion(t, readLog(t), map[string]any{"launched": 2.0, "verify": "unknown", "gone": 0.0})
}

func TestLaunchPicked_CanceledWaitIsUnknownWithoutListing(t *testing.T) {
	fakeClaudeBin(t)
	readLog := captureCompletionLog(t)

	ledger := newReviewLedger()
	client := ledger.client(t, prepareRunner(),
		pr.WithDispatchWait(func(ctx context.Context) error { return context.Canceled }))

	cmd, _, _ := newTestCmd()
	err := launchPicked(context.Background(), client, config.Config{}, cmd, pickRefs(1), emptyStore(t), false)
	if err == nil || !strings.Contains(err.Error(), "dispatch state is unknown") {
		t.Fatalf("error = %v, want the unknown wrapper", err)
	}
	if listCalls := ledger.calls("list"); listCalls != 2 {
		t.Errorf("List calls = %d, want 2 (admission + reservation) — a failed wait must not list", listCalls)
	}
	assertCompletion(t, readLog(t), map[string]any{"launched": 1.0, "verify": "unknown", "gone": 0.0})
}

func TestLaunchPicked_NoVerifySkipsWaitAndSweep(t *testing.T) {
	fakeClaudeBin(t)
	readLog := captureCompletionLog(t)

	ledger := newReviewLedger()
	// The same review that the verified run reports gone. Under --no-verify the
	// command must succeed: the flag drops the observation, not the dispatch.
	ledger.diesOnDispatch[pickWindowName(t, 1)] = true
	waits := 0
	client := ledger.client(t, prepareRunner(),
		pr.WithDispatchWait(func(context.Context) error { waits++; return nil }))

	cmd, _, _ := newTestCmd()
	if err := launchPicked(context.Background(), client, config.Config{}, cmd, pickRefs(1), emptyStore(t), true); err != nil {
		t.Fatalf("launchPicked: %v", err)
	}
	if waits != 0 {
		t.Errorf("waits = %d, want 0 under --no-verify", waits)
	}
	if listCalls := ledger.calls("list"); listCalls != 2 {
		t.Errorf("List calls = %d, want 2 (admission + reservation only)", listCalls)
	}
	// --no-verify is wait-only: the host check still ran.
	if ledger.calls("check") == 0 {
		t.Error("--no-verify must not skip the host check")
	}
	assertCompletion(t, readLog(t), map[string]any{"launched": 1.0, "verify": "skipped", "gone": 0.0})
}

func assertCompletion(t *testing.T, record map[string]any, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if got := record[key]; got != value {
			t.Errorf("completion log %s = %v, want %v (record: %v)", key, got, value, record)
		}
	}
}

// TestLaunchPicked_ReadsAndChecksTheHostBeforePreparing pins an ORDER, not just
// an outcome: the running-review count, then the host check, both with no
// review workspace and no record on disk; only then the reservation, the
// prepare and the start. Under --no-verify the delayed sweep is the only thing
// missing. A count nobody can read stops at the first step and leaves nothing.
func TestLaunchPicked_ReadsAndChecksTheHostBeforePreparing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noVerify bool
		listErr  error
		want     []string
	}{
		{"verified", false, nil, []string{"list", "check", "list", "target", "start", "list"}},
		{"no-verify", true, nil, []string{"list", "check", "list", "target", "start"}},
		{"unreadable count", false, errHostExploded, []string{"list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeClaudeBin(t)
			reviewTempRoot(t)
			sessionsDir := t.TempDir()
			leftovers := func() []string {
				records, _ := filepath.Glob(filepath.Join(sessionsDir, "*.json"))
				workspaces, _ := filepath.Glob(filepath.Join(os.TempDir(), sandbox.WorkspacePrefix+"*"))
				return append(records, workspaces...)
			}
			ledger := newReviewLedger()
			ledger.listErr = tc.listErr
			checked := false
			ledger.onCall = func(verb string) {
				if found := leftovers(); !checked && len(found) != 0 {
					t.Errorf("%s: %v exist before the host was checked", verb, found)
				}
				checked = checked || verb == "check"
			}
			client := ledger.client(t, prepareRunner(), pr.WithSessionsDir(sessionsDir))
			cmd, _, _ := newTestCmd()

			err := launchPicked(context.Background(), client, config.Config{}, cmd, pickRefs(42), emptyStore(t), tc.noVerify)
			if tc.listErr == nil && err != nil {
				t.Fatalf("launchPicked: %v", err)
			}
			if tc.listErr != nil && (err == nil || !strings.Contains(err.Error(), "cannot read the count of running reviews")) {
				t.Fatalf("error = %v, want the fail-closed unreadable-count refusal", err)
			}
			// Launch checks the host again before it starts anything; that
			// repeat is not part of the order this pins.
			var got []string
			for _, verb := range ledger.verbs {
				if verb != "check" || !slices.Contains(got, "check") {
					got = append(got, verb)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("host calls = %v, want %v", got, tc.want)
			}
			if found := leftovers(); (len(found) == 0) != (tc.listErr != nil) {
				t.Errorf("on disk afterwards: %v", found)
			}
		})
	}
}
