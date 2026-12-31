package pr

// Test plan for phase.go transitions, admission.go reservation, and the
// launch-path phase writes (forgectl#299 Task 2)
//
// transition (Classification: compare-and-write state machine under the lock)
//   [x] Refuses when the on-disk phase is not `from`, and mutates nothing
//   [x] Applies the mutation, sets the new phase, increments the revision
//   [x] Retries once on a revision mismatch and succeeds
//   [x] Returns errRecordRevisionMismatch on a second mismatch
//   [x] A legacy record refuses every transition
// reserve (Classification: admission decision, one lock hold)
//   [x] Two reserves at one free slot yield one preparing record and one
//       errReviewCapReached
//   [x] Refuses when List reports an unreadable record
//   [x] Refuses a ref that already has a queued record, naming its path
//   [x] A refusal writes no record
// Launch phases (Classification: crash-safety ordering)
//   [x] `launching` is on disk BEFORE the host is asked to start the review
//   [x] `active` carries the dispatch's identity
//   [x] A start error leaves needs-repair with `launch failed: …`
//   [x] A rename failure after a successful start leaves needs-repair
//       naming the terminal
//   [x] An invalid returned identity leaves needs-repair with the validation
//       reason
// PrepareMany (Classification: fan-out, one hold for N reservations)
//   [x] One lock hold covers every reservation and no clone runs inside it

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
)

// seedPhaseRecord writes one v2 record at the given phase and returns its path.
func seedPhaseRecord(t *testing.T, c *Client, ref Ref, phase Phase, workspace string) string {
	t.Helper()
	bc := Breadcrumb{
		Workspace: workspace, Ref: ref.String(), Agent: "claude",
		CreatedAt: time.Now().UTC(), Version: breadcrumbVersion, Phase: phase, Revision: 1,
	}
	if phase != PhaseQueued { // only an older build queued a review
		bc.TerminalHost = terminalHostHc
	}
	switch phase {
	case PhaseLaunching:
		bc.WindowID = nextHcID(true)
	case PhaseActive:
		bc.WindowID = nextHcID(false)
	case PhaseNeedsRepair:
		bc.RepairReason = "parked"
	}
	path, err := writeBreadcrumb(c.SessionsDir(), ref, bc)
	if err != nil {
		t.Fatalf("seed %s record: %v", phase, err)
	}
	return path
}

// seedLegacySession writes a record from before phases, which only a build that
// ran reviews in tmux wrote.
func seedLegacySession(t *testing.T, c *Client, ref Ref) (path, workspace string) {
	t.Helper()
	workspace = fakeWorkspace(t)
	path, err := writeBreadcrumb(c.SessionsDir(), ref, Breadcrumb{
		Workspace: workspace, Ref: ref.String(), Agent: "claude", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("seed legacy record: %v", err)
	}
	return path, workspace
}

func readRecord(t *testing.T, path string) Breadcrumb {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test-owned temp dir
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	bc, err := decodeBreadcrumb(data)
	if err != nil {
		t.Fatalf("decode record: %v", err)
	}
	return bc
}

func TestTransition_RefusesAWrongFromPhase(t *testing.T) {
	c := testClient(t, &exec.FakeRunner{})
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	path := seedPhaseRecord(t, c, ref, PhasePrepared, fakeWorkspace(t))

	err := c.transition(context.Background(), path, PhaseLaunching, PhaseActive, nil)
	if err == nil {
		t.Fatal("expected a refusal: the record is prepared, not launching")
	}
	if !strings.Contains(err.Error(), "prepared") || !strings.Contains(err.Error(), "launching") {
		t.Errorf("refusal %q does not name both the found and the expected phase", err)
	}
	bc := readRecord(t, path)
	if bc.Phase != PhasePrepared || bc.Revision != 1 {
		t.Errorf("a refusal mutated the record: phase=%q revision=%d", bc.Phase, bc.Revision)
	}
}

func TestTransition_AppliesMutationAndBumpsRevision(t *testing.T) {
	c := testClient(t, &exec.FakeRunner{})
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	path := seedPhaseRecord(t, c, ref, PhaseLaunching, fakeWorkspace(t))
	want := nextHcID(false)

	err := c.transition(context.Background(), path, PhaseLaunching, PhaseActive, func(bc *Breadcrumb) error {
		bc.WindowID = want
		return nil
	})
	if err != nil {
		t.Fatalf("transition: %v", err)
	}
	bc := readRecord(t, path)
	if bc.Phase != PhaseActive {
		t.Errorf("phase = %q, want active", bc.Phase)
	}
	if bc.Revision != 2 {
		t.Errorf("revision = %d, want 2", bc.Revision)
	}
	if bc.WindowID != want {
		t.Errorf("windowId = %q, want %q", bc.WindowID, want)
	}
}

// racingFS rewrites the destination record out from under the writer on the
// first n compare passes, so the compare-and-write mismatches exactly as a
// concurrent forgectl process would make it.
type racingFS struct {
	osRecordFS
	t       *testing.T
	races   int
	seen    int
	dest    string
	mu      sync.Mutex
	bumpRev int
}

func (r *racingFS) Lstat(path string) (os.FileInfo, error) {
	r.mu.Lock()
	if path == r.dest && r.seen < r.races {
		r.seen++
		r.bumpRev++
		r.rewrite(path, 1+r.bumpRev)
	}
	r.mu.Unlock()
	return r.osRecordFS.Lstat(path)
}

func (r *racingFS) rewrite(path string, rev int) {
	r.t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test-owned temp dir
	if err != nil {
		return
	}
	bc, err := decodeBreadcrumb(data)
	if err != nil {
		return
	}
	bc.Revision = rev
	out, err := encodeBreadcrumb(bc)
	if err != nil {
		return
	}
	_ = os.WriteFile(path, out, 0o600) //nolint:gosec // the test's own record path inside its own t.TempDir
}

func TestTransition_RetriesOnceOnARevisionMismatch(t *testing.T) {
	dir := t.TempDir()
	rfs := &racingFS{t: t, races: 1}
	c := New(&exec.FakeRunner{}, WithSessionsDir(dir), WithFindingsDir(t.TempDir()),
		WithRecordFS(rfs), WithLockWait(time.Second))
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	path := seedPhaseRecord(t, c, ref, PhaseLaunching, fakeWorkspace(t))
	rfs.dest = path

	if err := c.transition(context.Background(), path, PhaseLaunching, PhaseActive, func(bc *Breadcrumb) error {
		bc.WindowID = nextHcID(false)
		return nil
	}); err != nil {
		t.Fatalf("transition should survive one mismatch: %v", err)
	}
	if got := readRecord(t, path).Phase; got != PhaseActive {
		t.Errorf("phase = %q, want active", got)
	}
}

func TestTransition_SecondMismatchReturnsTheSentinel(t *testing.T) {
	dir := t.TempDir()
	rfs := &racingFS{t: t, races: 99}
	c := New(&exec.FakeRunner{}, WithSessionsDir(dir), WithFindingsDir(t.TempDir()),
		WithRecordFS(rfs), WithLockWait(time.Second))
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	path := seedPhaseRecord(t, c, ref, PhaseLaunching, fakeWorkspace(t))
	rfs.dest = path

	err := c.transition(context.Background(), path, PhaseLaunching, PhaseActive, func(bc *Breadcrumb) error {
		bc.WindowID = nextHcID(false)
		return nil
	})
	if !errors.Is(err, errRecordRevisionMismatch) {
		t.Fatalf("err = %v, want errRecordRevisionMismatch", err)
	}
}

func TestTransition_LegacyRecordRefusesEveryTransition(t *testing.T) {
	c := testClient(t, &exec.FakeRunner{})
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	path, _ := seedLegacySession(t, c, ref)

	for _, to := range []Phase{PhaseLaunching, PhaseActive, PhaseNeedsRepair} {
		err := c.transition(context.Background(), path, PhasePrepared, to, nil)
		if err == nil {
			t.Fatalf("legacy record accepted a transition to %s", to)
		}
		if !strings.Contains(err.Error(), "legacy") {
			t.Errorf("refusal %q does not name the legacy record", err)
		}
	}
}

// capRunner lets every command succeed; the host starts with no reviews.
func capRunner() *exec.FakeRunner { return &exec.FakeRunner{} }

func TestReserve_TwoLaunchersAtOneFreeSlotYieldOneReservation(t *testing.T) {
	dir := t.TempDir()
	mk := func() *Client {
		return New(capRunner(), WithSessionsDir(dir), WithFindingsDir(t.TempDir()),
			withRunnerHost(), WithLockWait(2*time.Second))
	}
	first, second := mk(), mk()
	refA := Ref{Owner: "o", Repo: "r", Number: 1}
	refB := Ref{Owner: "o", Repo: "r", Number: 2}

	pathA, err := first.reserve(context.Background(), refA, 1, PrepareOpts{Agent: "claude"})
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	if got := readRecord(t, pathA).Phase; got != PhasePreparing {
		t.Errorf("reserved record phase = %q, want preparing", got)
	}

	_, err = second.reserve(context.Background(), refB, 1, PrepareOpts{Agent: "claude"})
	var capped *errReviewCapReached
	if !errors.As(err, &capped) {
		t.Fatalf("second reserve = %v, want *errReviewCapReached", err)
	}
	if capped.Max != 1 || capped.Live != 1 {
		t.Errorf("cap error = {Max:%d Live:%d}, want {1 1}", capped.Max, capped.Live)
	}
	entries, _ := os.ReadDir(dir)
	records := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			records++
		}
	}
	if records != 1 {
		t.Errorf("records on disk = %d, want 1 — a refusal must write nothing", records)
	}
}

func TestReserve_RefusesOnAnUnreadableRecord(t *testing.T) {
	c := New(capRunner(), WithSessionsDir(t.TempDir()), WithFindingsDir(t.TempDir()),
		withRunnerHost(), WithLockWait(time.Second))
	bad := []byte(`{"workspace":"/tmp/forgectl-workflow-x","ref":"o/r#9","createdAt":"2026-09-11T00:00:00Z","futureKey":true}` + "\n")
	if err := os.WriteFile(filepath.Join(c.SessionsDir(), "o-r-9-1.json"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := c.reserve(context.Background(), Ref{Owner: "o", Repo: "r", Number: 1}, 4, PrepareOpts{Agent: "claude"})
	if err == nil {
		t.Fatal("expected a refusal on an unreadable record")
	}
	if !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("refusal %q does not name the unreadable record", err)
	}
}

func TestReserve_RefusesARefThatAlreadyHasARecord(t *testing.T) {
	c := New(capRunner(), WithSessionsDir(t.TempDir()), WithFindingsDir(t.TempDir()),
		withRunnerHost(), WithLockWait(time.Second))
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	existing := seedPhaseRecord(t, c, ref, PhasePreparing, "")

	_, err := c.reserve(context.Background(), ref, 4, PrepareOpts{Agent: "claude"})
	if err == nil {
		t.Fatal("expected a refusal: the ref already has a record")
	}
	if !strings.Contains(err.Error(), existing) {
		t.Errorf("refusal %q does not name the existing record %q", err, existing)
	}
}

func launchSession(t *testing.T, c *Client, ref Ref) Session {
	t.Helper()
	ws := fakeWorkspace(t)
	path := seedPhaseRecord(t, c, ref, PhasePrepared, ws)
	return Session{Ref: ref, Workspace: ws, Agent: "claude", Path: path, CreatedAt: time.Now().UTC()}
}

func fakeClaude(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // test stub, never executed
		t.Fatalf("write fake claude: %v", err)
	}
	t.Setenv("FORGECTL_CLAUDE_BIN", bin)
}

func TestLaunch_WritesLaunchingBeforeTheStartAndActiveAfter(t *testing.T) {
	fakeClaude(t)
	host := &fakeHost{}
	c := hostClient(t, host)
	sess := launchSession(t, c, Ref{Owner: "o", Repo: "r", Number: 1})

	// Observe the record at the instant the review is started.
	var atStart Phase
	host.onStart = func() { atStart = readRecord(t, sess.Path).Phase }

	d, err := c.Launch(context.Background(), sess, config.Config{})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if atStart != PhaseLaunching {
		t.Errorf("phase at the start = %q, want launching (fsynced BEFORE the review)", atStart)
	}
	bc := readRecord(t, sess.Path)
	if bc.Phase != PhaseActive {
		t.Fatalf("phase after launch = %q, want active", bc.Phase)
	}
	if bc.WindowID != d.WindowID || !validHcReviewID(bc.WindowID, true) {
		t.Errorf("record windowId = %q, want the dispatch's %q, a started identity", bc.WindowID, d.WindowID)
	}
}

func TestLaunch_StartErrorLeavesNeedsRepair(t *testing.T) {
	fakeClaude(t)
	c := hostClient(t, &fakeHost{startErr: errors.New("the host said no")})
	sess := launchSession(t, c, Ref{Owner: "o", Repo: "r", Number: 1})

	if _, err := c.Launch(context.Background(), sess, config.Config{}); err == nil {
		t.Fatal("expected Launch to fail")
	}
	bc := readRecord(t, sess.Path)
	if bc.Phase != PhaseNeedsRepair {
		t.Fatalf("phase = %q, want needs-repair", bc.Phase)
	}
	if !strings.HasPrefix(bc.RepairReason, "launch failed:") {
		t.Errorf("repairReason = %q, want a 'launch failed:' reason", bc.RepairReason)
	}
}

// TestCompleteLaunch_RefusesAnIdentityItCannotFindAgain: a host that hands back
// something other than a started herdr-core identity, a tmux one included,
// leaves the record parked rather than active with nothing to look for.
func TestCompleteLaunch_RefusesAnIdentityItCannotFindAgain(t *testing.T) {
	for _, id := range []string{"@7", "1\x1f2\x1f@3", testHcID(1, true), ""} {
		c := testClient(t, &exec.FakeRunner{})
		ref := Ref{Owner: "o", Repo: "r", Number: 1}
		ws := fakeWorkspace(t)
		path := seedPhaseRecord(t, c, ref, PhaseLaunching, ws)
		sess := Session{Ref: ref, Workspace: ws, Agent: "claude", Path: path}

		if err := c.completeLaunch(context.Background(), sess, Dispatch{Ref: ref, WindowID: id}); err == nil {
			t.Fatalf("identity %q was accepted", id)
		}
		bc := readRecord(t, path)
		if bc.Phase != PhaseNeedsRepair || !strings.Contains(bc.RepairReason, "validation") {
			t.Errorf("identity %q: record = %s %q, want needs-repair with the validation reason", id, bc.Phase, bc.RepairReason)
		}
	}
}

func TestLaunch_RenameFailureAfterTheStartLeavesNeedsRepairNamingIt(t *testing.T) {
	fakeClaude(t)
	host := &fakeHost{}
	// Fail the SECOND rename: the first is the launching write, the second is
	// the active write that follows a real start.
	c := hostClient(t, host, WithRecordFS(newFaultFSAt(t, "Rename", 2)))
	sess := launchSession(t, c, Ref{Owner: "o", Repo: "r", Number: 1})

	if _, err := c.Launch(context.Background(), sess, config.Config{}); err == nil {
		t.Fatal("expected Launch to fail when the active write cannot land")
	}
	bc := readRecord(t, sess.Path)
	if bc.Phase != PhaseNeedsRepair {
		t.Fatalf("phase = %q, want needs-repair", bc.Phase)
	}
	if !strings.Contains(bc.RepairReason, "terminal "+host.rows[0].Label+" exists") {
		t.Errorf("repairReason = %q, want it to name the terminal that exists", bc.RepairReason)
	}
}

func TestPrepareMany_ReservesUnderOneHoldAndNotAcrossTheClones(t *testing.T) {
	var mu sync.Mutex
	var log []string
	note := func(s string) { mu.Lock(); log = append(log, s); mu.Unlock() }

	fake := &exec.FakeRunner{RunFunc: func(name string, _ []string) (string, error) {
		note("run:" + name)
		return "", nil
	}}
	c := New(fake, WithSessionsDir(t.TempDir()), WithFindingsDir(t.TempDir()),
		withRunnerHost(), WithLockWait(2*time.Second))
	c.onLock = func(verb, event string) { note(event + ":" + verb) }

	refs := []Ref{
		{Owner: "o", Repo: "r", Number: 1},
		{Owner: "o", Repo: "r", Number: 2},
		{Owner: "o", Repo: "r", Number: 3},
	}
	_ = c.PrepareMany(context.Background(), refs, 8, PrepareOpts{Agent: "claude"})

	mu.Lock()
	defer mu.Unlock()
	start, end := -1, -1
	holds := 0
	for i, e := range log {
		if e == "acquire:reserve" {
			holds++
			if start < 0 {
				start = i
			}
		}
		if e == "release:reserve" && end < 0 && start >= 0 {
			end = i
		}
	}
	if holds != 1 {
		t.Fatalf("reserve holds = %d, want exactly 1 for %d refs: %v", holds, len(refs), log)
	}
	for _, e := range log[start:end] {
		if e == "run:git" || e == "run:gh" {
			t.Errorf("a clone ran inside the reservation hold: %v", log)
		}
	}
}

func TestKnownPhases_RosterIsSaneAndAgreesWithValid(t *testing.T) {
	roster := KnownPhases()
	if len(roster) == 0 {
		t.Fatal("KnownPhases() is empty")
	}
	seen := map[Phase]bool{}
	for _, p := range roster {
		if p == "" || p == anyPhase {
			t.Errorf("roster contains the empty/wildcard phase %q", p)
		}
		if seen[p] {
			t.Errorf("roster lists %q twice", p)
		}
		seen[p] = true
		if !p.valid() {
			t.Errorf("roster phase %q is not valid()", p)
		}
	}
	if Phase("bogus").valid() {
		t.Error("an unknown phase reads as valid")
	}
	// A caller mutating the returned slice must not corrupt the roster.
	roster[0] = "mutated"
	if KnownPhases()[0] == "mutated" || Phase("mutated").valid() {
		t.Error("KnownPhases() exposes the backing roster")
	}
}
