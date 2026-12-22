package cli

// Test plan for newPrListCmd / reviewStatus (forgectl#242)
//
// reviewStatus (Classification: pure rendering helper, fail-soft)
//   [x] Happy: each state the host reports has its own word
//   [x] Unhappy: a state nobody could read renders "?"
//
// newPrListCmd (Classification: cobra command, host cross-check)
//   [x] Happy: a session whose review is live renders "live"
//   [x] Happy: a session whose terminal vanished renders "terminal gone" — the
//       forgectl#242 case, where the launch succeeded, the breadcrumb landed,
//       and the agent then died
//   [x] Unhappy: List erroring renders "?" and the command still EXITS ZERO —
//       a host read failure must not fail `pr list`

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/pr"
)

// TestPrListJSON_KeySet pins the exact per-row key set of `pr list --json`.
func TestPrListJSON_KeySet(t *testing.T) {
	ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}
	ledger := listLedger(nil)
	got, err := runPrList2JSON(t, ledger, ref)
	if err != nil {
		t.Fatalf("pr list --json: %v", err)
	}

	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got), &rows); err != nil {
		t.Fatalf("stdout did not parse as a JSON array: %v\n%s", err, got)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1: %s", len(rows), got)
	}
	want := []string{"ref", "created_at", "path", "status", "phase", "repair_reason", "note", "address"}
	if len(rows[0]) != len(want) {
		t.Fatalf("row keys = %v, want exactly %v", keysOf(rows[0]), want)
	}
	for _, k := range want {
		if _, ok := rows[0][k]; !ok {
			t.Errorf("missing key %q; got %v", k, keysOf(rows[0]))
		}
	}
}

// TestPrListJSON_RowsMatchHumanTable asserts the JSON row's ref/status carry
// the same values the human table's columns 1 and 4 show.
func TestPrListJSON_RowsMatchHumanTable(t *testing.T) {
	ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}
	ledger := listLedger(nil, "shell")

	humanOut, err := runPrList(t, ledger, ref)
	if err != nil {
		t.Fatalf("pr list: %v", err)
	}

	ledger2 := listLedger(nil, "shell")
	jsonOut, err := runPrList2JSON(t, ledger2, ref)
	if err != nil {
		t.Fatalf("pr list --json: %v", err)
	}

	var rows []struct {
		Ref    string `json:"ref"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if !strings.Contains(humanOut, rows[0].Ref) {
		t.Errorf("json ref %q not found in human table:\n%s", rows[0].Ref, humanOut)
	}
	if rows[0].Status != "live" {
		t.Errorf("status = %q, want %q", rows[0].Status, "live")
	}
}

// TestPrListJSON_EmptyIsArrayNeverNull: no active sessions must encode as
// [], never null, so a caller can range over it unconditionally.
func TestPrListJSON_EmptyIsArrayNeverNull(t *testing.T) {
	got := runPrListOverJSON(t, listLedger(nil), nil, nil)
	if strings.TrimSpace(got) != "[]" {
		t.Errorf("no-sessions --json = %q, want []", got)
	}
}

// TestPrListJSON_EmptyIsArrayNeverNull_StdoutOnlyOnSuccess pins the "no
// stderr on success under --json" clause.
func TestPrListJSON_NoStderrOnSuccess(t *testing.T) {
	sessionsDir := t.TempDir()
	client := newReviewLedger().client(t, dashRunner("[]"), pr.WithSessionsDir(sessionsDir))
	cmd := newPrListCmd(client)
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("pr list --json: %v", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty on success", stderr.String())
	}
}

// runPrList2JSON is runPrList's --json sibling: launches one real review
// session against l, then runs `pr list --json` over it.
func runPrList2JSON(t *testing.T, l *reviewLedger, ref pr.Ref) (string, error) {
	t.Helper()
	client := launchedReview(t, l, ref)
	cmd := newPrListCmd(client)
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"--json"})
	err := cmd.ExecuteContext(context.Background())
	return stdout.String(), err
}

// runPrListOverJSON is runPrListOver's --json sibling.
func runPrListOverJSON(t *testing.T, l *reviewLedger, live, stale []pr.Ref) string {
	t.Helper()
	sessionsDir := t.TempDir()
	seedSummaries(t, sessionsDir, live, stale)
	client := l.client(t, dashRunner("[]"), pr.WithSessionsDir(sessionsDir))

	cmd := newPrListCmd(client)
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"--json"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("pr list --json: %v", err)
	}
	return stdout.String()
}

// listLedger is a host running a review under each of names. listErr, when
// non-nil, makes List fail — the unreadable-host case.
func listLedger(listErr error, names ...string) *reviewLedger {
	l := newReviewLedger()
	l.listErr = listErr
	for _, name := range names {
		l.addLive(name)
	}
	return l
}

// launchedReview prepares and launches one real review of ref on l, and returns
// the client. l's listErr applies from then on.
func launchedReview(t *testing.T, l *reviewLedger, ref pr.Ref) *pr.Client {
	t.Helper()
	fakeClaudeBin(t)
	reviewTempRoot(t)
	client := l.client(t, dashRunner("[]"))
	listErr := l.listErr
	l.listErr = nil
	sess, err := client.Prepare(context.Background(), ref, pr.PrepareOpts{Agent: "claude"})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if _, err := client.Launch(context.Background(), sess, config.Config{}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	l.listErr = listErr
	return client
}

// runPrList launches one real review session against l, then runs
// `pr list` over it and returns stdout plus the command's error.
func runPrList(t *testing.T, l *reviewLedger, ref pr.Ref) (string, error) {
	t.Helper()
	client := launchedReview(t, l, ref)

	cmd := newPrListCmd(client)
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(context.Background())
	return stdout.String(), err
}

// runPrListOver runs `pr list` against a client whose session-state dir was
// seeded directly, so stale records (whose workspace no longer exists) can be
// staged — a real Prepare can only produce live ones.
func runPrListOver(t *testing.T, l *reviewLedger, live, stale []pr.Ref) string {
	t.Helper()
	sessionsDir := t.TempDir()
	seedSummaries(t, sessionsDir, live, stale)
	client := l.client(t, dashRunner("[]"), pr.WithSessionsDir(sessionsDir))

	cmd := newPrListCmd(client)
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("pr list: %v", err)
	}
	return stdout.String()
}

// TestPrList_StaleOnlyAsksTheHostNothing pins the cost contract: a list of
// nothing but stale records asks the review host nothing.
func TestPrList_StaleOnlyAsksTheHostNothing(t *testing.T) {
	ledger := listLedger(nil, "shell")
	got := runPrListOver(t, ledger, nil, []pr.Ref{
		{Owner: "cameronsjo", Repo: "forgectl", Number: 1},
		{Owner: "cameronsjo", Repo: "forgectl", Number: 2},
	})

	if len(ledger.verbs) != 0 {
		t.Errorf("a stale-only list must ask the host nothing; got %v", ledger.verbs)
	}
	if strings.Count(got, workspaceMissingStatus) != 2 {
		t.Errorf("both stale rows must report %q:\n%s", workspaceMissingStatus, got)
	}
	if strings.Contains(got, "terminal gone") || strings.Contains(got, "\t?\n") {
		t.Errorf("a stale row must not borrow a terminal status:\n%s", got)
	}
}

// TestPrList_MixedBatchesOnlyLiveRefs pins that a mixed list costs exactly ONE
// liveness read, and that an unreadable host degrades only the live rows — a
// stale row's status never depends on it.
func TestPrList_MixedBatchesOnlyLiveRefs(t *testing.T) {
	liveRef := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 1}
	staleRef := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 2}
	ledger := listLedger(errHostExploded)
	got, _, _ := listOverPhased(t, ledger, []phasedRecord{
		{ref: liveRef, phase: pr.PhaseActive, withWorkspace: true, hcID: ledgerID(1, false)},
		{ref: staleRef, phase: pr.PhaseActive, staleWorkspace: true, hcID: ledgerID(2, false)},
	})

	// listOverPhased runs the command twice, once with --json.
	if n := ledger.calls("list"); n != 2 {
		t.Errorf("a mixed list must cost exactly one liveness read, got %d over two runs: %v", n, ledger.verbs)
	}

	var liveLine, staleLine string
	for _, line := range strings.Split(got, "\n") {
		switch {
		case strings.Contains(line, liveRef.String()):
			liveLine = line
		case strings.Contains(line, staleRef.String()):
			staleLine = line
		}
	}
	if liveLine == "" || staleLine == "" {
		t.Fatalf("both rows must render:\n%s", got)
	}
	// Status is field 4, phase 5, reason 6, note 7, address 8.
	if !strings.HasSuffix(liveLine, "\t?\tactive\t\t\tt1") {
		t.Errorf("the live row must degrade to %q under an unreadable host: %q", "?", liveLine)
	}
	if !strings.HasSuffix(staleLine, "\t"+workspaceMissingStatus+"\tactive\t\t\tt2") {
		t.Errorf("the stale row must report %q whatever the host says: %q", workspaceMissingStatus, staleLine)
	}
}

// TestPrList_AnOlderReviewReadsAsCouldNotTell: a review an older forgectl
// started in tmux is listed with its note, beside the others, and nothing asks
// the host about it. This build cannot look, so it says neither running nor
// gone.
func TestPrList_AnOlderReviewReadsAsCouldNotTell(t *testing.T) {
	older := pr.Ref{Owner: "o", Repo: "r", Number: 1}
	mine := pr.Ref{Owner: "o", Repo: "r", Number: 2}
	name, err := pr.ReviewWindowName(mine)
	if err != nil {
		t.Fatal(err)
	}
	ledger := newReviewLedger()
	ledger.live = []pr.HostedReview{{ID: ledgerID(2, false), Name: name, State: pr.StateLive, Label: "t2"}}
	human, rows, _ := listOverPhased(t, ledger, []phasedRecord{
		{ref: older, phase: pr.PhaseActive, withWorkspace: true},
		{ref: mine, phase: pr.PhaseActive, withWorkspace: true, hcID: ledgerID(2, false)},
	})
	for _, want := range []string{
		"\t?\tactive\t\t" + olderReviewNote + "\t\n",
		"\tlive\tactive\t\t\tt2\n",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("pr list lacks a row ending %q:\n%s", want, human)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("--json rows = %+v, want both reviews", rows)
	}
	for _, r := range rows {
		if r.Ref == older.String() && (r.Status != "?" || r.Note != olderReviewNote) {
			t.Errorf("--json row = %+v, want status ? and the older note", r)
		}
	}
}

// statusID is a well-formed herdr-core identity for records whose state the
// test supplies.
const statusID = "hc:hc-default-session:" +
	"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc:" +
	"00000000000000000000000000000001:t1:1700000000001"

// TestReviewStatus pins every status `pr list` prints for a review with a live
// workspace. A state nobody could read is "?", never anything definite.
func TestReviewStatus(t *testing.T) {
	hc := pr.Ref{Owner: "o", Repo: "r", Number: 1}
	older := pr.Ref{Owner: "o", Repo: "r", Number: 2}
	byRef := map[pr.Ref]pr.SessionSummary{}
	for _, s := range seedPhasedSummaries(t, t.TempDir(), []phasedRecord{
		{ref: hc, phase: pr.PhaseActive, withWorkspace: true, hcID: statusID},
		{ref: older, phase: pr.PhaseActive, withWorkspace: true},
	}) {
		byRef[s.Ref()] = s
	}
	for _, tc := range []struct {
		ref   pr.Ref
		state pr.ReviewState
		want  string
	}{
		{hc, pr.StateLive, "live"},
		{hc, pr.StateFinished, "finished"},
		{hc, pr.StateGone, "terminal gone"},
		{hc, pr.StateUnknown, "?"},
		{older, pr.StateUnknown, "?"},
	} {
		live := prListReviews{states: map[string]pr.ReviewState{byRef[tc.ref].Path(): tc.state}}
		if got := sessionStatus(byRef[tc.ref], live); got != tc.want {
			t.Errorf("%s in state %d = %q, want %q", tc.ref, tc.state, got, tc.want)
		}
	}
	if got := sessionStatus(byRef[hc], prListReviews{}); got != "?" {
		t.Errorf("status with nothing read = %q, want ?", got)
	}
	if reviewNote(byRef[hc]) != "" || reviewNote(byRef[older]) != olderReviewNote {
		t.Errorf("notes = %q and %q, want only the older review marked", reviewNote(byRef[hc]), reviewNote(byRef[older]))
	}
	if byRef[hc].TerminalAddress() != "t1" || byRef[older].TerminalAddress() != "" {
		t.Errorf("addresses = %q and %q, want t1 for the hc review alone", byRef[hc].TerminalAddress(), byRef[older].TerminalAddress())
	}
}

func TestPrList_LiveWindow(t *testing.T) {
	ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}
	ledger := listLedger(nil, "shell")
	got, err := runPrList(t, ledger, ref)
	if err != nil {
		t.Fatalf("pr list: %v", err)
	}
	if !strings.Contains(got, "\tlive\tactive\t\t\tt3\n") {
		t.Errorf("pr list output missing the \"live\" status column (field 4) before the phase column:\n%s", got)
	}
	if !strings.Contains(got, ref.String()) {
		t.Errorf("pr list output missing the ref:\n%s", got)
	}

	// The COLUMN CONTRACT, pinned by position and not merely by suffix.
	// README documents field 3 as the breadcrumb `pr teardown` is fed, so a
	// suffix check on the status alone is not enough: a future change could
	// insert a column at position 2, keep status last, pass every other
	// assertion here, and still hand `cut -f3` a timestamp.
	line := strings.TrimSuffix(got, "\n")
	fields := strings.Split(line, "\t")
	if len(fields) != 8 {
		t.Fatalf("pr list row has %d tab-separated fields, want exactly 8 (ref, created, breadcrumb, status, phase, reason, note, address):\n%s", len(fields), got)
	}
	if fields[0] != ref.String() {
		t.Errorf("field 1 = %q, want the ref %q", fields[0], ref.String())
	}
	if !strings.HasSuffix(fields[2], ".json") {
		t.Errorf("field 3 = %q, want the breadcrumb path — this is the field `pr teardown` is fed", fields[2])
	}
	if fields[3] != "live" {
		t.Errorf("field 4 = %q, want the status %q", fields[3], "live")
	}
	// A launch leaves a version-2 record, so the session reports its phase here. The legacy "-" rendering is pinned separately, over a
	// seeded pre-phase record.
	if fields[4] != "active" {
		t.Errorf("field 5 = %q, want %q — the phase the launch records", fields[4], "active")
	}
}

// TestPrList_TerminalGone is forgectl#242 end to end: the breadcrumb is on disk
// but no terminal exists, so the row must read "terminal gone" instead of listing
// the session as active forever.
func TestPrList_TerminalGone(t *testing.T) {
	human, _, _ := listOverPhased(t, newReviewLedger(), []phasedRecord{
		{ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}, phase: pr.PhaseActive, withWorkspace: true, hcID: ledgerID(9, false)},
	})
	if !strings.Contains(human, "\tterminal gone\tactive\t\t\tt9\n") {
		t.Errorf("pr list output missing \"terminal gone\" for a vanished review:\n%s", human)
	}
}

// TestPrList_UnreadableHost_DegradesAndSucceeds is the single biggest risk in
// this change, pinned: an unreadable host must degrade to "?" and MUST NOT
// fail the command or render "terminal gone".
func TestPrList_UnreadableHost_DegradesAndSucceeds(t *testing.T) {
	ref := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 9}
	ledger := listLedger(errHostExploded)
	got, err := runPrList(t, ledger, ref)
	if err != nil {
		t.Fatalf("pr list must succeed when the host is unreadable, got: %v", err)
	}
	if !strings.Contains(got, "\t?\tactive\t\t\tt2\n") {
		t.Errorf("pr list output missing the \"?\" status (field 4) for an unreadable host:\n%s", got)
	}
	if strings.Contains(got, "terminal gone") {
		t.Errorf("an unreadable host must NOT render \"terminal gone\" — that would flag every "+
			"healthy review as dead:\n%s", got)
	}
}

// listOverPhased runs `pr list` (human and --json) over records seeded through
// the real loader, and returns both outputs plus the summaries for dash.
func listOverPhased(t *testing.T, l *reviewLedger, recs []phasedRecord) (human string, jsonRows []prListRowJSON, summaries []pr.SessionSummary) {
	t.Helper()
	dir := t.TempDir()
	summaries = seedPhasedSummaries(t, dir, recs)
	run := func(args ...string) string {
		client := l.client(t, dashRunner("[]"), pr.WithSessionsDir(dir))
		cmd := newPrListCmd(client)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs(args)
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("pr list %v: %v", args, err)
		}
		return out.String()
	}
	human = run()
	if err := json.Unmarshal([]byte(run("--json")), &jsonRows); err != nil {
		t.Fatalf("--json did not parse: %v", err)
	}
	return human, jsonRows, summaries
}

// TestPrList_ShowsWhyASessionNeedsRepair is forgectl#542: the reason `pr dash`
// and `pr repair` show must be on `pr list` too, worded and capped identically,
// in both the human row (a sixth column) and --json.
func TestPrList_ShowsWhyASessionNeedsRepair(t *testing.T) {
	long := "launch failed:\tx\ny " + strings.Repeat("stderr noise ", 100)
	repairRef := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 41}
	queuedRef := pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 43}
	human, rows, summaries := listOverPhased(t, newReviewLedger(), []phasedRecord{
		{ref: repairRef, phase: pr.PhaseNeedsRepair, repairReason: long},
		{ref: queuedRef, phase: pr.PhaseQueued},
	})

	byRef := map[string]prListRowJSON{}
	for _, r := range rows {
		byRef[r.Ref] = r
	}
	want := repairReasonLine(long)
	if !strings.HasSuffix(want, termsafe.TruncatedMarker) {
		t.Fatalf("fixture reason should be capped: %q", want)
	}
	if got := byRef[repairRef.String()].RepairReason; got != want {
		t.Errorf("json repair_reason = %q, want the dash-capped %q", got, want)
	}
	if got := byRef[queuedRef.String()].RepairReason; got != "" {
		t.Errorf("a queued row carries repair_reason %q, want empty", got)
	}

	// REASON is the sixth tab-separated column, the dash-capped text on a
	// needs-repair row and empty elsewhere; the first five are untouched.
	for _, s := range summaries {
		var line string
		for _, l := range strings.Split(human, "\n") {
			if strings.HasPrefix(l, s.Ref().String()+"\t") {
				line = l
			}
		}
		if line == "" {
			t.Fatalf("no human row for %s:\n%s", s.Ref(), human)
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 8 {
			t.Fatalf("%s: %d columns, want 8: %q", s.Ref(), len(cols), line)
		}
		if cols[4] != phaseLabel(s) {
			t.Errorf("%s: field 5 = %q, want the phase %q unchanged", s.Ref(), cols[4], phaseLabel(s))
		}
		wantReason := ""
		if s.Phase() == pr.PhaseNeedsRepair {
			wantReason = want
		}
		if cols[5] != wantReason {
			t.Errorf("%s: field 6 = %q, want %q", s.Ref(), cols[5], wantReason)
		}
	}
}

// TestPrTeardown_NotesAnUnresponsiveHostOnStderr: when herdr-core never
// answers, the review's state is unknown, so teardown removes nothing and says
// so on stderr — the slog warning alone is discarded by default. The note says
// the record was parked, and it really was. The not-parked wording is pinned by
// TestCleanupFailureLine_TimeoutNotParked.
func TestPrTeardown_NotesAnUnresponsiveHostOnStderr(t *testing.T) {
	dir := t.TempDir()
	ws, err := os.MkdirTemp("", "forgectl-workflow-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ws) })
	path := seedRepairRecord(t, dir, "o/r#1", "active", ws)
	ledger := newReviewLedger()
	ledger.hang = true
	client := ledger.client(t, &exec.FakeRunner{}, pr.WithSessionsDir(dir), pr.WithTTYCheck(func() bool { return false }))

	// The parent deadline stands in for the package's own (unexported) budget:
	// either way the host call is cut off and its state unknown.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	stdout, note, err := runPrTeardown(ctx, client, path)
	if !errors.Is(err, pr.ErrWindowKillTimedOut) || errors.Is(err, pr.ErrRecordNotParked) {
		t.Fatalf("err = %v, want ErrWindowKillTimedOut with the record parked", err)
	}
	if !strings.Contains(note, "may still be running") || !strings.Contains(note, "the record is parked as needs-repair") {
		t.Errorf("stderr = %q, want the unresponsive-host note, saying the record was parked", note)
	}
	assertTeardownRemovedNothing(t, stdout, path, ws)
}

// TestPrTeardown_RefusesAnOlderReviewAndNamesTheWayOut: teardown and cleanup
// leave a review an older forgectl started in tmux alone, and stderr says why
// and what to do.
func TestPrTeardown_RefusesAnOlderReviewAndNamesTheWayOut(t *testing.T) {
	dir := t.TempDir()
	older := seedPhasedSummaries(t, dir, []phasedRecord{
		{ref: pr.Ref{Owner: "o", Repo: "r", Number: 1}, phase: pr.PhaseActive, withWorkspace: true},
	})[0]
	client := newReviewLedger().client(t, &exec.FakeRunner{}, pr.WithSessionsDir(dir), pr.WithTTYCheck(func() bool { return false }))
	wants := []string{"this build cannot see", "previous forgectl release", "close its tmux window by hand", older.Path()}

	stdout, stderr, err := runPrTeardown(context.Background(), client, older.Path())
	if !errors.Is(err, pr.ErrOlderReview) {
		t.Fatalf("teardown = %v, want ErrOlderReview", err)
	}
	for _, want := range wants {
		if !strings.Contains(stderr, want) {
			t.Errorf("teardown stderr = %q, want %q", stderr, want)
		}
	}
	assertTeardownRemovedNothing(t, stdout, older.Path())

	line := cleanupFailureLine(pr.CleanupFailure{Path: older.Path(), Err: err})
	for _, want := range append(wants, "refused ") {
		if !strings.Contains(line, want) {
			t.Errorf("cleanup line = %q, want %q", line, want)
		}
	}
}

func runPrTeardown(ctx context.Context, client *pr.Client, path string) (stdout, stderr string, err error) {
	cmd := newPrTeardownCmd(client)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{path})
	err = cmd.ExecuteContext(ctx)
	return out.String(), errOut.String(), err
}

func assertTeardownRemovedNothing(t *testing.T, stdout string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if strings.Contains(stdout, "torn down") {
		t.Errorf("stdout claims a teardown: %q", stdout)
	}
}

// TestPrListHelpNamesEveryStatusValue is forgectl#815 item 6: the STATUS
// column's help lists every value reviewStatus can print.
//
// Mutation that turns it red: drop "terminal gone" from `pr list`'s Long.
func TestPrListHelpNamesEveryStatusValue(t *testing.T) {
	long := strings.Join(strings.Fields(newPrListCmd(nil).Long), " ")
	for _, value := range []string{"live", "finished", "terminal gone", "?", olderReviewNote} {
		if !strings.Contains(long, value) {
			t.Errorf("pr list --help does not name the value %q", value)
		}
	}
}
