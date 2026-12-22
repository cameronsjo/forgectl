package pr

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
)

var hcRef = Ref{Owner: "o", Repo: "r", Number: 1}

// seedHc writes a herdr-core record of ref in phase holding id.
func seedHc(t *testing.T, c *Client, ref Ref, phase Phase, workspace, id string) string {
	t.Helper()
	bc := Breadcrumb{
		Workspace: workspace, Ref: ref.String(), Host: ref.Host, Agent: "claude", CreatedAt: time.Now().UTC(),
		Version: breadcrumbVersion, Phase: phase, Revision: 1, WindowID: id, TerminalHost: terminalHostHc,
	}
	if phase == PhaseNeedsRepair {
		bc.RepairReason = "parked"
	}
	path, err := writeBreadcrumb(c.SessionsDir(), ref, bc)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// TestHcTeardown_ASecondOneAfterARefusalStillFindsTheReview: the refused
// teardown parks the record. If that dropped the identity, the second would
// have nothing to look for, read "gone", and remove the record and workspace of
// a review that is still running.
//
// Mutation that turns it red: clear WindowID for every record in
// markNeedsRepairLocked.
func TestHcTeardown_ASecondOneAfterARefusalStillFindsTheReview(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	path, ws, id := seedActive(t, c, host, hcRef, StateLive)

	host.unseen = []string{mustWindowName(t, hcRef)}
	for i := range 2 {
		if err := c.Teardown(ctx, path); !errors.Is(err, ErrWindowStateUnreadable) || !UnsettledOnHerdrCore(err) {
			t.Fatalf("Teardown %d = %v, want a herdr-core refusal", i+1, err)
		}
		if bc := readRecord(t, path); bc.Phase != PhaseNeedsRepair || bc.WindowID != id || !exists(ws) {
			t.Fatalf("after teardown %d: %s %q, workspace kept = %v; want it parked with its identity", i+1, bc.Phase, bc.WindowID, exists(ws))
		}
	}

	host.unseen = nil
	if err := c.Teardown(ctx, path); err != nil {
		t.Fatalf("Teardown once the host answers = %v", err)
	}
	if len(host.ended) != 1 || exists(path) || exists(ws) {
		t.Errorf("ended = %v, record left = %v, workspace left = %v; want the review ended first", host.ended, exists(path), exists(ws))
	}
}

// TestHcLaunch_ACrashBeforeTheFinalWriteLeavesTheReviewFindable stops the
// launch where a crash would: the review is running and the record still says
// launching.
func TestHcLaunch_ACrashBeforeTheFinalWriteLeavesTheReviewFindable(t *testing.T) {
	fakeClaude(t)
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	sess := launchSession(t, c, hcRef)

	var atStart Breadcrumb
	host.onStart = func() {
		atStart = readRecord(t, sess.Path)
		c.fs = failingRecordFS{c.fs} // nothing more reaches disk
	}
	if _, err := c.Launch(ctx, sess, config.Config{}); err == nil {
		t.Fatal("Launch succeeded with every later record write failing")
	}
	c.fs = osRecordFS{}

	bc := readRecord(t, sess.Path)
	parsed, err := ParseHcReviewID(bc.WindowID)
	if bc.Phase != PhaseLaunching || err != nil || !parsed.Pending || bc.WindowID != atStart.WindowID {
		t.Fatalf("record = %s %q, want launching with the identity recorded before Start (%q)", bc.Phase, bc.WindowID, atStart.WindowID)
	}
	if _, live, _, ok := c.Admit(ctx, 4); !ok || live != 1 {
		t.Errorf("Admit = live %d, ok %v; want the one review counted once", live, ok)
	}
	if err := c.Teardown(ctx, sess.Path); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if len(host.ended) != 1 || len(host.rows) != 0 || exists(sess.Path) {
		t.Errorf("ended = %v, still running = %v, record left = %v", host.ended, host.rows, exists(sess.Path))
	}
}

// TestHcLaunch_ChecksTheReviewerBeforeTheRecordSaysLaunching: a teardown while
// the record says launching finds no terminal and reads the review as gone, so
// the checks that take seconds run first. One that fails leaves nothing behind.
func TestHcLaunch_ChecksTheReviewerBeforeTheRecordSaysLaunching(t *testing.T) {
	const version = "2.1.346 (Claude Code)"
	for name, tc := range map[string]struct {
		rejects  bool  // claude refuses the settings document
		checkErr error // the host refuses to start a review
		moved    bool  // another forgectl parks the record during the checks
		want     Phase
	}{
		"all pass":                    {want: PhaseActive},
		"claude rejects the settings": {rejects: true, want: PhaseNeedsRepair},
		"the host refuses":            {checkErr: errors.New("no core"), want: PhaseNeedsRepair},
		"the record moved meanwhile":  {moved: true, want: PhaseNeedsRepair},
	} {
		t.Run(name, func(t *testing.T) {
			fakeClaude(t)
			ctx := context.Background()
			host := &fakeHost{}
			c := hostClient(t, host)
			ws := fakeWorkspace(t)
			path := seedHc(t, c, hcRef, PhasePrepared, ws, "")
			sess := Session{Ref: hcRef, Workspace: ws, Agent: "claude", Path: path, CreatedAt: time.Now().UTC()}

			during := map[Phase]int{}
			answer := claudeAnswering(version, tc.rejects)
			swapClaudeProbe(t, func(ctx context.Context, bin, dir string, env []string, args ...string) (string, error) {
				during[readRecord(t, path).Phase]++
				return answer(ctx, bin, dir, env, args...)
			})
			host.onCheck = func() error {
				during[readRecord(t, path).Phase]++
				if tc.moved {
					if err := c.markNeedsRepair(ctx, path, "parked by another", reviewAt{}); err != nil {
						t.Fatal(err)
					}
				}
				return tc.checkErr
			}
			var atStart Phase
			host.onStart = func() { atStart = readRecord(t, path).Phase }

			_, err := c.Launch(ctx, sess, config.Config{})
			if len(during) != 1 || during[PhasePrepared] == 0 {
				t.Errorf("phases during the checks = %v, want prepared throughout", during)
			}
			bc := readRecord(t, path)
			if bc.Phase != tc.want {
				t.Errorf("phase after the launch = %q, want %q", bc.Phase, tc.want)
			}
			if tc.want == PhaseActive {
				if err != nil || atStart != PhaseLaunching {
					t.Errorf("Launch = %v, phase at Start = %q; want launching", err, atStart)
				}
				return
			}
			if err == nil || len(host.started) != 0 || bc.WindowID != "" {
				t.Errorf("Launch = %v, started %d, identity %q; want a refusal that started nothing", err, len(host.started), bc.WindowID)
			}
			if got := bc.RepairReason; tc.moved != (got == "parked by another") {
				t.Errorf("repair reason = %q", got)
			}
			for _, prefix := range []string{reviewTmpPrefix, reviewSettingsPrefix} {
				if left := reviewSiblings(t, ws, prefix); len(left) != 0 {
					t.Errorf("a refused launch left %v", left)
				}
			}
		})
	}
}

// failingRecordFS refuses every new record write.
type failingRecordFS struct{ recordFS }

func (failingRecordFS) OpenExclusive(string) (recordFile, error) {
	return nil, errors.New("disk is gone")
}

// TestHcLaunch_AFailedLaunchKeepsItsIdentityOnlyIfSomethingMayRun: a launch
// that proved it started nothing leaves nothing to ask a host about, so its
// record can go even while herdr-core cannot be read.
func TestHcLaunch_AFailedLaunchKeepsItsIdentityOnlyIfSomethingMayRun(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*fakeHost)
		keep bool
	}{
		"no target":     {func(h *fakeHost) { h.targetErr = errors.New("no core") }, false},
		"not started":   {func(h *fakeHost) { h.startErr = &hostError{ErrReviewNotStarted, errors.New("refused")} }, false},
		"may have been": {func(h *fakeHost) { h.startErr = errors.New("lost the answer") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			fakeClaude(t)
			ctx := context.Background()
			host := &fakeHost{}
			tc.set(host)
			c := hostClient(t, host)
			sess := launchSession(t, c, hcRef)
			if _, err := c.Launch(ctx, sess, config.Config{}); err == nil {
				t.Fatal("Launch succeeded")
			}
			if bc := readRecord(t, sess.Path); bc.Phase != PhaseNeedsRepair || (bc.WindowID != "") != tc.keep {
				t.Fatalf("record = %s %q, want needs-repair, identity kept = %v", bc.Phase, bc.WindowID, tc.keep)
			}
			host.findErr = errors.New("no answer")
			if err := c.Teardown(ctx, sess.Path); (err != nil) != tc.keep || exists(sess.Path) != tc.keep {
				t.Errorf("Teardown with the host down = %v, record left = %v; want refused = %v", err, exists(sess.Path), tc.keep)
			}
		})
	}
}

// TestHcTeardown_LeavesANewerReviewOfTheSamePRRunning: a parked record does not
// block a new launch, so two reviews can share a name.
func TestHcTeardown_LeavesANewerReviewOfTheSamePRRunning(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	neverStarted := seedHc(t, c, hcRef, PhaseNeedsRepair, "", "")
	finished := host.put(mustWindowName(t, hcRef), StateFinished)
	parked := seedHc(t, c, hcRef, PhaseNeedsRepair, fakeWorkspace(t), finished.ID)
	_, _, running := seedActive(t, c, host, hcRef, StateLive)

	for _, path := range []string{neverStarted, parked} {
		if err := c.Teardown(ctx, path); err != nil {
			t.Fatalf("Teardown: %v", err)
		}
	}
	if len(host.ended) != 1 || len(host.rows) != 1 || host.rows[0].ID != running {
		t.Errorf("ended %d, left %v; want only the finished review ended and %s running", len(host.ended), host.rows, running)
	}
}

// TestHcRepair_AParkedRecordDoesNotShowItsNeighborsState: the review of a parked
// record is gone while a newer review of the same PR runs. Showing the parked
// one as live would send the operator to the wrong record.
func TestHcRepair_AParkedRecordDoesNotShowItsNeighborsState(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	parked := seedHc(t, c, hcRef, PhaseNeedsRepair, fakeWorkspace(t), testHcID(1, false))
	seedActive(t, c, host, hcRef, StateLive)

	report, err := c.Repair(ctx, RepairOpts{})
	if err != nil || len(report.Items) != 1 || report.Items[0].RecordPath != parked {
		t.Fatalf("Repair = %+v, %v; want the parked record alone", report.Items, err)
	}
	if live := report.Items[0].WindowLive; live == nil || *live {
		t.Errorf("WindowLive = %v, want not running", live)
	}

	records, _, err := c.List(ctx)
	if err != nil || len(records) != 2 {
		t.Fatalf("List = %+v, %v", records, err)
	}
	states, _ := c.WindowsLiveForListing(ctx, records)
	for _, r := range records {
		want := StateLive
		if r.Path() == parked {
			want = StateGone
		}
		if states[r.Path()] != want {
			t.Errorf("%s record = %d, want %d", r.Phase(), states[r.Path()], want)
		}
	}
}

// TestHcTeardown_EndsAReviewWhoseWorkspaceIsGone: herdr-core keeps a finished
// terminal, so dropping only the record would leave it with nothing pointing at
// it.
func TestHcTeardown_EndsAReviewWhoseWorkspaceIsGone(t *testing.T) {
	ctx := context.Background()
	for _, state := range []ReviewState{StateLive, StateFinished} {
		host := &fakeHost{}
		c := hostClient(t, host)
		path, ws, id := seedActive(t, c, host, hcRef, state)
		if err := os.RemoveAll(ws); err != nil {
			t.Fatal(err)
		}
		host.findErr = errors.New("no answer")
		if err := c.Teardown(ctx, path); err == nil || !exists(path) {
			t.Fatalf("Teardown with the host down = %v, record kept = %v; want it refused and kept", err, exists(path))
		}
		if bc := readRecord(t, path); bc.Phase != PhaseNeedsRepair || bc.WindowID != id {
			t.Errorf("record = %s %q, want parked with its identity", bc.Phase, bc.WindowID)
		}
		host.findErr = nil
		if err := c.Teardown(ctx, path); err != nil || len(host.ended) != 1 || exists(path) {
			t.Errorf("Teardown = %v, ended = %v, record left = %v", err, host.ended, exists(path))
		}
	}
}

func TestHcListing_OneUnreadableReviewDoesNotHideTheOthers(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{}
	c := hostClient(t, host)
	want := map[Ref]ReviewState{}
	for n, state := range []ReviewState{StateLive, StateFinished, StateUnknown, StateGone} {
		ref := Ref{Owner: "o", Repo: "r", Number: n + 1}
		seedActive(t, c, host, ref, state)
		want[ref] = state
	}
	records, _, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states, _ := c.WindowsLiveForListing(ctx, records)
	for _, r := range records {
		if got, state := states[r.Path()], want[r.Ref()]; got != state {
			t.Errorf("%s = %d, want %d", r.Ref(), got, state)
		}
	}
}

// TestHcRecordedIDs_AreKeyedByName: a ref that differs from the record's only in
// GitHub host has the same review name, so the identity must still reach the
// host.
func TestHcRecordedIDs_AreKeyedByName(t *testing.T) {
	ctx := context.Background()
	host := &fakeHost{unseen: []string{mustWindowName(t, hcRef)}}
	c := hostClient(t, host)
	recorded := hcRef
	recorded.Host = "ghe.example.test"
	seedHc(t, c, recorded, PhaseActive, fakeWorkspace(t), testHcID(1, false))
	records, _, err := c.List(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("List = %v, %v", records, err)
	}
	if states := c.WindowsLive(ctx, records); states[records[0].Path()] != StateUnknown {
		t.Errorf("state = %d, want could not tell: the host was not given the recorded identity", states[records[0].Path()])
	}
}

// TestRawRecord_AnUnreadableIdentityIsNotAMissingOne: both gates that act on a
// record this build cannot decode must refuse, on either host.
func TestRawRecord_AnUnreadableIdentityIsNotAMissingOne(t *testing.T) {
	ctx := context.Background()
	for name, fields := range map[string]string{
		"hc, not a string":  `"terminalHost":"hc","windowId":{"core":"x"}`,
		"hc, null":          `"terminalHost":"hc","windowId":null`,
		"hc, other format":  `"terminalHost":"hc","windowId":"hc2:something"`,
		"tmux, not an id":   `"windowId":7`,
		"tmux, hc id":       `"windowId":"` + testHcID(1, false) + `"`,
		"an unknown host":   `"terminalHost":"zellij"`,
		"host not a string": `"terminalHost":3`,
	} {
		t.Run(name, func(t *testing.T) {
			run := &exec.FakeRunner{} // tmux answers with no windows
			c := New(run, WithReviewHost(&fakeHost{}), WithSessionsDir(t.TempDir()), WithTTYCheck(func() bool { return false }))
			raw := []byte(`{"ref":"o/r#1","version":3,"phase":"active",` + fields + "}\n")
			path := filepath.Join(c.SessionsDir(), "o-r-1-1.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Repair(ctx, RepairOpts{Record: path, Apply: true, Yes: true, ForgetIfAbsent: true}); err == nil || !exists(path) {
				t.Errorf("set aside = %v, record kept = %v; want a refusal", err, exists(path))
			}
			aside := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, raw)
			if _, err := c.Prune(ctx, defaultPruneOpts()); err != nil || !exists(aside) {
				t.Errorf("Prune = %v, file kept = %v; want it kept", err, exists(aside))
			}
		})
	}
}

// TestOlderReview_IsFoundOnTmuxAndOnlyThere drives a record an older forgectl
// wrote on a client whose new reviews run on herdr-core.
func TestOlderReview_IsFoundOnTmuxAndOnlyThere(t *testing.T) {
	// An active record holds a tmux window id, which parking has to clear.
	for phase, id := range map[Phase]string{PhaseLaunching: "", PhaseActive: tmuxWindowID("123", "456", "@5")} {
		t.Run(string(phase), func(t *testing.T) { olderReviewIsFoundOnTmux(t, phase, id) })
	}
}

func olderReviewIsFoundOnTmux(t *testing.T, phase Phase, id string) {
	ctx := context.Background()
	host := &fakeHost{}
	name := mustWindowName(t, hcRef)
	var tmuxDown bool
	run := reviewServer(name)
	answer := run.RunFunc
	run.RunFunc = func(bin string, args []string) (string, error) {
		if bin == "tmux" && tmuxDown {
			return "", errors.New("boom")
		}
		return answer(bin, args)
	}
	c := New(run, WithReviewHost(host), WithTmuxSession("forgectl"), WithSessionsDir(t.TempDir()),
		WithTTYCheck(func() bool { return false }))

	if _, live, _, ok := c.Admit(ctx, 4); !ok || live != 0 || len(run.Calls) != 0 {
		t.Fatalf("Admit with no older record = live %d, ok %v, %d tmux calls; want tmux left alone", live, ok, len(run.Calls))
	}

	ws := fakeWorkspace(t)
	path, err := writeBreadcrumb(c.SessionsDir(), hcRef, Breadcrumb{
		Workspace: ws, Ref: hcRef.String(), Agent: "claude", CreatedAt: time.Now().UTC(),
		Version: breadcrumbVersion, Phase: phase, Revision: 1, WindowID: id,
	})
	if err != nil {
		t.Fatal(err)
	}
	records, _, err := c.List(ctx)
	if err != nil || len(records) != 1 || !records[0].StartedByOlderForgectl() {
		t.Fatalf("List = %+v, %v; want one record from an older forgectl", records, err)
	}
	if states, _ := c.WindowsLiveForListing(ctx, records); states[path] != StateLive {
		t.Errorf("state = %d, want live from tmux", states[path])
	}
	if _, live, _, ok := c.Admit(ctx, 4); !ok || live != 1 {
		t.Errorf("Admit = live %d, ok %v; want the older review to hold a slot", live, ok)
	}
	tmuxDown = true
	if _, live, _, ok := c.Admit(ctx, 4); !ok || live != 1 {
		t.Errorf("Admit with tmux down = live %d, ok %v; want it counted, and new reviews still allowed", live, ok)
	}
	if err := c.Teardown(ctx, path); err == nil || UnsettledOnHerdrCore(err) || !exists(ws) {
		t.Fatalf("Teardown with tmux down = %v, workspace kept = %v; want a tmux refusal", err, exists(ws))
	}
	if bc := readRecord(t, path); bc.Phase != PhaseNeedsRepair || bc.WindowID != "" || bc.TerminalHost != "" {
		t.Errorf("parked record = %+v, want the shape an older build reads", bc)
	}
	tmuxDown = false
	if err := c.Teardown(ctx, path); err != nil || exists(path) || exists(ws) {
		t.Errorf("Teardown = %v, record left = %v, workspace left = %v", err, exists(path), exists(ws))
	}
	if _, killed := findCallVerb(run.Calls, "tmux", "kill-window"); !killed || len(host.asked) != 0 || len(host.ended) != 0 {
		t.Errorf("tmux window killed = %v, herdr-core asked to act on %v %v; want tmux only", killed, host.asked, host.ended)
	}
}

func TestSummary_StartedByOlderForgectl(t *testing.T) {
	for _, tc := range []struct {
		host  string
		phase Phase
		want  bool
	}{
		{"", "", true},
		{"", PhaseActive, true},
		{"", PhaseLaunching, true},
		{"", PhaseNeedsRepair, true},
		{"", PhaseQueued, false},
		{"", PhasePrepared, false},
		{terminalHostHc, PhaseActive, false},
	} {
		if got := (SessionSummary{terminalHost: tc.host, phase: tc.phase}).StartedByOlderForgectl(); got != tc.want {
			t.Errorf("host %q phase %q = %v, want %v", tc.host, tc.phase, got, tc.want)
		}
	}
}

func TestHcRecord_WhichIdentityEachPhaseMayHold(t *testing.T) {
	const none = ""
	pending, started := testHcID(1, true), testHcID(1, false)
	tmuxID := tmuxWindowID("1", "2", "@3")
	for _, tc := range []struct {
		phase Phase
		host  string
		id    string
		ok    bool
	}{
		{PhasePreparing, "hc", none, true}, {PhasePreparing, "hc", pending, false},
		{PhasePrepared, "hc", none, true}, {PhasePrepared, "hc", started, false},
		{PhaseLaunching, "hc", pending, true}, {PhaseLaunching, "hc", none, false}, {PhaseLaunching, "hc", tmuxID, false},
		{PhaseActive, "hc", started, true}, {PhaseActive, "hc", pending, false}, {PhaseActive, "hc", tmuxID, false}, {PhaseActive, "hc", none, false},
		{PhaseNeedsRepair, "hc", none, true}, {PhaseNeedsRepair, "hc", pending, true}, {PhaseNeedsRepair, "hc", started, true}, {PhaseNeedsRepair, "hc", "hc:junk", false},
		{PhaseActive, "", tmuxID, true}, {PhaseActive, "", started, false}, {PhaseNeedsRepair, "", tmuxID, false}, {PhaseLaunching, "", tmuxID, false},
		{PhaseActive, "zellij", started, false},
	} {
		bc := validRecord()
		bc.Version, bc.Revision, bc.Phase, bc.TerminalHost, bc.WindowID = breadcrumbVersion, 1, tc.phase, tc.host, tc.id
		if tc.phase == PhaseNeedsRepair {
			bc.RepairReason = "parked"
		}
		if err := validateBreadcrumbRecord(bc); (err == nil) != tc.ok {
			t.Errorf("%s on %q with %q: %v, want accepted = %v", tc.phase, tc.host, tc.id, err, tc.ok)
		}
	}
}

func TestHcReviewID_ParsesOnlyWhatItWrites(t *testing.T) {
	for _, id := range []string{testHcID(1, true), testHcID(1, false)} {
		if parsed, err := ParseHcReviewID(id); err != nil || parsed.String() != id {
			t.Errorf("ParseHcReviewID(%q) = %q, %v", id, parsed, err)
		}
	}
	good := testHcID(1, false)
	for _, id := range []string{
		"", "hc:", "@1", tmuxWindowID("1", "2", "@3"), good + ":x", good[1:], strings.ToUpper(good),
		strings.Replace(good, "hc-default-session", "tmux-default", 1),
		strings.Replace(good, ":t1:", ":7:", 1), strings.Replace(good, ":17", ":+17", 1), strings.Replace(good, ":17", ":-17", 1),
	} {
		if _, err := ParseHcReviewID(id); err == nil {
			t.Errorf("ParseHcReviewID(%q) was accepted", id)
		}
	}
	if len(widestHcReviewID) < len(good) || len(widestWindowID) < len(widestHcReviewID) || len(widestWindowID) < len(widestTmuxWindowID) {
		t.Error("the reserved width is narrower than an identity some host writes")
	}
	// The placeholder in a pending identity is never one hc could be asked about
	// by mistake: it does not survive into the stored form.
	raw, _ := json.Marshal(testHcID(1, true)) //nolint:errchkjson // a string cannot fail
	if strings.Contains(string(raw), pendingTerminal+":") {
		t.Errorf("pending identity %s names a terminal", raw)
	}
}
