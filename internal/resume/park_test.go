// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package resume

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// parkFake is a session's process and terminal. The transcript, registry and
// store it is parked against are real files under a fixture.
type parkFake struct {
	*fakeEnv
	worker     bool
	captureErr error
	onCapture  func()
	locateErr  error
	closeErr   error
	closed     []string
}

func (f *parkFake) Capture(string) error {
	f.order = append(f.order, "capture")
	if f.onCapture != nil {
		f.onCapture()
	}
	return f.captureErr
}
func (f *parkFake) IsWorker(int) (bool, error) { return f.worker, nil }
func (f *parkFake) Locate(context.Context, OutdatedSession) (ParkHost, string, error) {
	return parkFakeHost{f}, testPane, f.locateErr
}

type parkFakeHost struct{ f *parkFake }

func (h parkFakeHost) Pane(ctx context.Context, p string) (PaneState, error) { return h.f.Pane(ctx, p) }
func (h parkFakeHost) Screen(ctx context.Context, p string) (string, error) {
	return h.f.Screen(ctx, p)
}
func (h parkFakeHost) Close(_ context.Context, pane string, _ int) error {
	h.f.order = append(h.f.order, "close")
	h.f.closed = append(h.f.closed, pane)
	return h.f.closeErr
}

type parkCase struct {
	*fixture
	env *parkFake
	req ParkRequest
	cwd string
}

// newParkCase is one live session every check passes, last active 3h ago.
func newParkCase(t *testing.T) *parkCase {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("parking is unix-only")
	}
	f := newFixture(t)
	pinPids(t, map[int]bool{testPid: true})
	c := &parkCase{fixture: f, env: &parkFake{fakeEnv: newFakeEnv()}, cwd: t.TempDir()}
	c.registryFile(testPid, testSID, c.cwd, "idle-one")
	c.transcript(testSID, c.cwd, "main", "t")
	old := time.Now().Add(-3 * time.Hour)
	c.touch(c.transcriptFile(), old)
	c.env.obs.Entry.UpdatedAt = old.UnixMilli()
	var clock fakeClock
	opts := clock.opts(&[]RestartEvent{})
	clock.now = time.Now()
	c.req = ParkRequest{
		Paths: f.Paths, Filters: []string{testSID}, Env: c.env, Options: opts,
		Ancestors: func() map[int]bool { return nil },
		ReadOnly:  func(string) (bool, error) { return false, nil },
	}
	return c
}

func (c *parkCase) transcriptFile() string {
	return filepath.Join(c.Paths.projectsDir(), claudeproject.Slug(c.cwd), testSID+".jsonl")
}

func (c *parkCase) touch(path string, at time.Time) {
	c.t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		c.t.Fatal(err)
	}
}

func (c *parkCase) park() []ParkEvent {
	c.t.Helper()
	events, err := Park(context.Background(), c.req)
	if err != nil {
		c.t.Fatal(err)
	}
	return events
}

func TestPark_StopsRecordsThenCloses(t *testing.T) {
	c := newParkCase(t)
	events := c.park()
	if len(events) != 1 || events[0].State != ParkParked {
		t.Fatalf("events = %+v", events)
	}
	if got := strings.Join(c.env.order, ","); got != "capture,terminate,close" {
		t.Errorf("order = %s", got)
	}
	m, ok := LoadParked(c.Paths.StoreDir)[testSID]
	if !ok || m.Cwd != c.cwd {
		t.Fatalf("mark = %+v, %v", m, ok)
	}
	pinPids(t, nil)
	got, err := Scan(c.Paths, Opts{ParkedOnly: true})
	if err != nil || len(got) != 1 || got[0].ParkedAt.IsZero() || got[0].Cwd != c.cwd {
		t.Fatalf("Scan = %+v, %v", got, err)
	}
}

// TestPark_NeverStopsAnUnsafeSession breaks one condition at a time.
func TestPark_NeverStopsAnUnsafeSession(t *testing.T) {
	cases := map[string]struct {
		mutate func(*parkCase)
		want   string
	}{
		"busy":              {func(c *parkCase) { c.env.obs.Entry.Status = "busy" }, `"busy"`},
		"open prompt":       {func(c *parkCase) { c.env.obs.Entry.Status = "waiting" }, `"waiting"`},
		"background shell":  {func(c *parkCase) { c.env.obs.Entry.Status = "shell" }, `"shell"`},
		"unknown status":    {func(c *parkCase) { c.env.obs.Entry.Status = "" }, "not idle"},
		"draft":             {func(c *parkCase) { c.env.obs.Screen = screen("❯ half a thought") }, reasonDraft},
		"unreadable screen": {func(c *parkCase) { c.env.obs.ScreenErr = errors.New("x") }, "could not read"},
		"pid reused":        {func(c *parkCase) { c.env.obs.Proc.ExecPath = "/bin/sleep" }, "not running a claude"},
		"not foreground":    {func(c *parkCase) { c.env.obs.Pane.ForegroundPIDs = nil }, "foreground"},
		"no terminal":       {func(c *parkCase) { c.env.locateErr = errors.New("in no pane") }, "in no pane"},
		"worker":            {func(c *parkCase) { c.env.worker = true }, "worker"},
		"read-only worker":  {func(c *parkCase) { c.req.ReadOnly = func(string) (bool, error) { return true, nil } }, "read-only"},
		"own ancestor":      {func(c *parkCase) { c.req.Ancestors = func() map[int]bool { return map[int]bool{testPid: true} } }, "inside it"},
		"resume refuses":    {func(c *parkCase) { c.req.CheckResume = func(Session) error { return errors.New("no claude") } }, "no claude"},
		"capture fails":     {func(c *parkCase) { c.env.captureErr = errors.New("disk full") }, "disk full"},
		"no transcript":     {func(c *parkCase) { _ = os.Remove(c.transcriptFile()) }, "no transcript"},
		"no turn yet":       {func(c *parkCase) { c.write(c.transcriptFile(), `{"type":"ai-title","aiTitle":"user"}`+"\n") }, "no transcript"},
		"transcript in another folder": {func(c *parkCase) {
			_ = os.Remove(c.transcriptFile())
			c.transcript(testSID, "/elsewhere", "main", "t")
		}, "no transcript"},
		"two processes": {func(c *parkCase) {
			pinPids(c.t, map[int]bool{testPid: true, 7: true})
			c.registryFile(7, testSID, c.cwd, "")
			// The older entry, so the scan still picks testPid.
			c.write(filepath.Join(c.Paths.registryDir(), "7.json"), `{"pid":7,"sessionId":"`+testSID+`","cwd":"`+c.cwd+`","updatedAt":1}`)
		}, "2 processes"},
		"subagent at work": {func(c *parkCase) {
			c.write(filepath.Join(strings.TrimSuffix(c.transcriptFile(), ".jsonl"), "subagents", "agent-1.jsonl"), "{}\n")
		}, "subagents"},
		"subagent silent as long as a Bash command may run": {func(c *parkCase) {
			f := filepath.Join(strings.TrimSuffix(c.transcriptFile(), ".jsonl"), "subagents", "agent-1.jsonl")
			c.write(f, "{}\n")
			c.touch(f, time.Now().Add(-11*time.Minute))
		}, "subagents"},
		"workflow agent at work": {func(c *parkCase) {
			c.write(filepath.Join(strings.TrimSuffix(c.transcriptFile(), ".jsonl"), "subagents", "workflows", "wf_1", "agent-1.jsonl"), "{}\n")
		}, "subagents"},
		"second process starts during the capture": {func(c *parkCase) {
			c.env.onCapture = func() {
				pinPids(c.t, map[int]bool{testPid: true, 7: true})
				c.registryFile(7, testSID, c.cwd, "")
			}
		}, "2 processes"},
		"turns busy during the capture": {func(c *parkCase) {
			c.env.onCapture = func() { c.env.obs.Entry.Status = "busy" }
		}, `"busy"`},
		"draft typed during the capture": {func(c *parkCase) {
			c.env.onCapture = func() { c.env.obs.Screen = screen("❯ wait") }
		}, reasonDraft},
		"active again during the capture": {func(c *parkCase) {
			c.req.Idle = time.Hour
			c.env.onCapture = func() { c.touch(c.transcriptFile(), time.Now()) }
		}, "active again"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newParkCase(t)
			tc.mutate(c)
			events := c.park()
			if len(events) != 1 || events[0].State != ParkSkipped || !strings.Contains(events[0].Detail, tc.want) {
				t.Errorf("events = %+v, want skipped naming %q", events, tc.want)
			}
			if c.env.terminated != 0 || len(c.env.closed) != 0 || len(LoadParked(c.Paths.StoreDir)) != 0 {
				t.Error("a refused session was stopped, closed or recorded")
			}
		})
	}
}

func TestPark_IdleCountsRealActivity(t *testing.T) {
	c := newParkCase(t)
	c.req.Filters, c.req.Idle = nil, 2*time.Hour
	// Another session's Stop hook stamps every live session's record.
	c.storeRecord(testSID, c.cwd, time.Now(), "")
	if got := c.park(); len(got) != 1 || got[0].State != ParkParked {
		t.Fatalf("3h idle = %+v, want parked", got)
	}

	c = newParkCase(t)
	c.req.Filters, c.req.Idle = nil, 2*time.Hour
	c.touch(c.transcriptFile(), time.Now().Add(-5*time.Minute))
	if got := c.park(); len(got) != 0 {
		t.Fatalf("active 5m ago = %+v, want not selected", got)
	}
}

func TestPark_FinishedSubagentDoesNotBlock(t *testing.T) {
	c := newParkCase(t)
	f := filepath.Join(strings.TrimSuffix(c.transcriptFile(), ".jsonl"), "subagents", "agent-1.jsonl")
	c.write(f, "{}\n")
	c.touch(f, time.Now().Add(-16*time.Minute))
	if got := c.park(); len(got) != 1 || got[0].State != ParkParked {
		t.Fatalf("events = %+v, want parked", got)
	}
}

func TestPark_DryRunChangesNothing(t *testing.T) {
	c := newParkCase(t)
	c.req.DryRun = true
	if got := c.park(); len(got) != 1 || got[0].State != ParkReady {
		t.Fatalf("events = %+v", got)
	}
	if len(c.env.order) != 0 || len(LoadParked(c.Paths.StoreDir)) != 0 {
		t.Fatalf("dry run acted: %v", c.env.order)
	}
}

func TestPark_FailuresAreNotRecordedAsParked(t *testing.T) {
	c := newParkCase(t)
	c.env.ignoresSIGTERM = true
	got := c.park()[0]
	if got.State != ParkFailed || len(c.env.closed) != 0 || len(LoadParked(c.Paths.StoreDir)) != 0 {
		t.Fatalf("surviving process: %+v, closed %v", got, c.env.closed)
	}

	c = newParkCase(t)
	c.write(parkedDir(c.Paths.StoreDir), "a file where the list goes")
	got = c.park()[0]
	if got.State != ParkFailed || got.Manual != ManualResume(testSID) || len(c.env.closed) != 0 {
		t.Fatalf("unwritable list: %+v, closed %v", got, c.env.closed)
	}

	c = newParkCase(t)
	c.env.closeErr = errors.New("a dev server runs")
	got = c.park()[0]
	if got.State != ParkParked || !strings.Contains(got.Detail, "left open: a dev server runs") {
		t.Fatalf("pane left open: %+v", got)
	}
}

func TestPark_CancelBetweenSessions(t *testing.T) {
	c := newParkCase(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := Park(ctx, c.req)
	if err != nil || len(got) != 1 || got[0].State != ParkLeft || c.env.terminated != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// TestPark_CancelDuringACheckIsNotASkip: a skip would let an interrupted
// --idle run exit 0.
func TestPark_CancelDuringACheckIsNotASkip(t *testing.T) {
	c := newParkCase(t)
	ctx, cancel := context.WithCancel(context.Background())
	c.env.onPane = func(int) { cancel() }
	got, err := Park(ctx, c.req)
	if err != nil || len(got) != 1 || got[0].State != ParkLeft || c.env.terminated != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestSystemParkEnv_IsWorker(t *testing.T) {
	for name, tc := range map[string]struct {
		env  []string
		want bool
	}{
		"launched by a session":          {[]string{"FORGECTL_WORKER=x"}, true},
		"launched from a plain terminal": {[]string{"FORGECTL_DRAIN_WORKER=1"}, true},
		"not a worker":                   {[]string{"HOME=/h"}, false},
	} {
		pinProc(t, tc.env, nil)
		if got, err := (SystemParkEnv{}).IsWorker(1); err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, tc.want)
		}
	}
}

func TestPark_Selection(t *testing.T) {
	c := newParkCase(t)
	c.req.Filters = []string{"no-such"}
	if _, err := Park(context.Background(), c.req); !errors.Is(err, ErrNoLiveMatch) {
		t.Errorf("no match: %v", err)
	}
	c.req.Filters = nil
	if _, err := Park(context.Background(), c.req); err == nil {
		t.Error("no selector was accepted")
	}
	if c.env.terminated != 0 {
		t.Error("something was stopped")
	}
	a, b := Session{ID: "aaaa"}, Session{ID: "bbbb", Cwd: "/w/aaaa"}
	if got, err := MatchAll([]Session{a, b}, []string{"aaaa"}); err != nil || len(got) != 1 || got[0].ID != "aaaa" {
		t.Errorf("whole id = %+v, %v; want that session alone", got, err)
	}
}

// TestSnapshot_UnmarksAResumedSession: a snapshot that sees another process
// drops the mark, even one older than the park (/resume typed in it), and one
// that still sees the parked process keeps it.
func TestSnapshot_UnmarksAResumedSession(t *testing.T) {
	c := newParkCase(t)
	now := time.Now()
	if err := MarkParked(c.Paths.StoreDir, ParkedMark{ID: testSID, Cwd: c.cwd, ParkedAt: now, Pid: testPid}); err != nil {
		t.Fatal(err)
	}
	Snapshot(c.Paths, now)
	if len(LoadParked(c.Paths.StoreDir)) != 1 {
		t.Fatal("a snapshot of the process being parked dropped its mark")
	}
	pinPids(t, map[int]bool{7: true})
	c.registryFile(7, testSID, c.cwd, "")
	Snapshot(c.Paths, now)
	if len(LoadParked(c.Paths.StoreDir)) != 0 {
		t.Fatal("a resumed session is still marked")
	}
}

func TestSystemParkEnv_CaptureNeedsAFreshRecord(t *testing.T) {
	c := newParkCase(t)
	env := NewSystemParkEnv(c.Paths, nil, nil, nil)
	if err := env.Capture(testSID); err != nil {
		t.Fatalf("live session: %v", err)
	}
	pinPids(t, nil) // no longer live, so only the old record is there
	if err := env.Capture(testSID); err == nil {
		t.Fatal("a record from an earlier pass was taken as a capture")
	}
}

// TestSystemParkEnv_CaptureNeedsEveryTaskFile: Snapshot drops a task file it
// cannot parse, or keeps an older body, and stopping the session then loses it.
func TestSystemParkEnv_CaptureNeedsEveryTaskFile(t *testing.T) {
	c := newParkCase(t)
	env := NewSystemParkEnv(c.Paths, nil, nil, nil)
	dir := TaskDirFor(c.Paths, testSID)
	c.task(dir, "1", "kept")
	c.task(dir, "2", "also kept")
	if err := env.Capture(testSID); err != nil {
		t.Fatalf("readable tasks: %v", err)
	}
	c.write(filepath.Join(dir, "3.json"), "{")
	if err := env.Capture(testSID); err == nil || !strings.HasSuffix(err.Error(), "not saved: 3") {
		t.Errorf("a new file that does not parse: %v", err)
	}
	c.remove(filepath.Join(dir, "3.json"))
	c.write(filepath.Join(dir, "2.json"), "{")
	if err := env.Capture(testSID); err == nil || !strings.HasSuffix(err.Error(), "not saved: 2") {
		t.Errorf("a saved task whose file no longer parses: %v", err)
	}
}

// --- terminals

type fakeHCReader struct {
	get      string
	getErr   error
	text     string
	complete bool
}

func (f *fakeHCReader) GetJSON(context.Context, string) ([]byte, error) {
	return []byte(f.get), f.getErr
}
func (f *fakeHCReader) ReadText(context.Context, string) ([]byte, bool, error) {
	return []byte(f.text), f.complete, nil
}

type fakeHCPanes struct {
	unlisted bool
	agents   int
	closed   []string
}

func (f *fakeHCPanes) TerminalPane(_ context.Context, term string) (string, int, error) {
	if f.unlisted {
		return "", 0, nil
	}
	return "pane-" + term, f.agents, nil
}
func (f *fakeHCPanes) ClosePane(_ context.Context, pane string) error {
	f.closed = append(f.closed, pane)
	return nil
}

func hcGet(root, fg int, state, labels string) string {
	return `{"address":"t7","state":"` + state + `","pid":` + itoa(root) + `,"labels":{` + labels + `},"foreground":{"name":"claude","pid":` + itoa(fg) + `}}`
}

func pinProc(t *testing.T, env []string, kids map[int][]int) {
	t.Helper()
	prevEnv, prevKids := processEnv, childPids
	processEnv = func(int) ([]string, error) { return env, nil }
	childPids = func(pid int) ([]int, error) { return kids[pid], nil }
	t.Cleanup(func() { processEnv, childPids = prevEnv, prevKids })
}

func TestLocate(t *testing.T) {
	t.Setenv("HC_SESSION", "")
	paneList := `{"result":{"panes":[{"pane_id":"w1:p1","agent_session":{"agent":"claude","value":"` + testSID + `"}}]}}`
	hcEnv := []string{"HC_TERMINAL_ID=t7"}
	cases := map[string]struct {
		env      []string
		hc       HCReader
		list     string
		agents   int
		unlisted bool
		wantPane string
		wantErr  string
	}{
		"hc foreground":   {env: hcEnv, hc: &fakeHCReader{get: hcGet(5, testPid, "live", "")}, list: paneList, wantPane: "t7"},
		"in no tab":       {env: hcEnv, hc: &fakeHCReader{get: hcGet(5, testPid, "live", "")}, unlisted: true, wantErr: "no herdr-app tab"},
		"agents under it": {env: hcEnv, hc: &fakeHCReader{get: hcGet(5, testPid, "live", "")}, agents: 1, wantErr: "agent terminal"},
		"nested in hc":    {env: hcEnv, hc: &fakeHCReader{get: hcGet(5, 999999, "live", "")}, wantErr: "foreground of t7"},
		"no core":         {env: hcEnv, wantErr: "no hc core"},
		"other core":      {env: append([]string{"HC_SESSION=work"}, hcEnv...), hc: &fakeHCReader{get: hcGet(5, testPid, "live", "")}, wantErr: "another hc session"},
		"review":          {env: hcEnv, hc: &fakeHCReader{get: hcGet(5, testPid, "live", `"forgectl.role":"review"`)}, wantErr: "review"},
		"herdr inside hc": {env: append([]string{"HERDR_PANE_ID=w1:p1"}, hcEnv...), hc: &fakeHCReader{get: hcGet(5, 999999, "live", "")}, list: paneList, wantPane: "w1:p1"},
		"herdr":           {env: []string{"HERDR_PANE_ID=w0:p9"}, list: paneList, wantPane: "w1:p1"},
		"plain terminal":  {list: `{"result":{"panes":[]}}`, wantErr: "no herdr pane or hc terminal"},
		"hc names no foreground, claude is the terminal's program": {env: hcEnv, hc: &fakeHCReader{get: `{"address":"t7","state":"live","pid":` + itoa(testPid) + `}`}, wantPane: "t7"},
		"hc names no foreground, a shell is":                       {env: hcEnv, hc: &fakeHCReader{get: `{"address":"t7","state":"live","pid":5}`}, wantErr: "foreground of t7"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			pinProc(t, tc.env, nil)
			run := &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return tc.list, nil }}
			env := NewSystemParkEnv(Paths{}, run, tc.hc, &fakeHCPanes{agents: tc.agents, unlisted: tc.unlisted})
			_, pane, err := env.Locate(context.Background(), testSession())
			if pane != tc.wantPane || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("Locate = %q, %v; want %q, error %q", pane, err, tc.wantPane, tc.wantErr)
			}
		})
	}
}

// TestHCPane_AcceptsAChildInTheForeground: hc can name a program claude
// started, which still proves claude holds the terminal.
func TestHCPane_AcceptsAChildInTheForeground(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("reads real process parents")
	}
	h := hcParkHost{hc: &fakeHCReader{get: hcGet(5, os.Getpid(), "live", "")}}
	want := testSession()
	want.Pid = os.Getppid()
	st, err := h.Pane(context.Background(), "t7")
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := checkPane(want, Observation{Pane: st}); !ok {
		t.Fatalf("checkPane = %+v", c)
	}
}

func TestHCScreen_RefusesACutScreen(t *testing.T) {
	h := hcParkHost{hc: &fakeHCReader{text: screen("❯")}}
	if _, err := h.Screen(context.Background(), "t7"); err == nil {
		t.Fatal("a cut screen was accepted")
	}
}

func TestHCClose(t *testing.T) {
	pinProc(t, nil, map[int][]int{6: {60}})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tc := range map[string]struct {
		hc     *fakeHCReader
		shell  int
		closed bool
	}{
		"shell is back":       {&fakeHCReader{get: hcGet(5, 5, "live", "")}, 5, true},
		"program exited":      {&fakeHCReader{get: hcGet(5, 5, "finished", "")}, 5, true},
		"terminal removed":    {&fakeHCReader{getErr: hcadapter.ErrNoTerminal}, 5, true},
		"background job":      {&fakeHCReader{get: hcGet(6, 6, "live", "")}, 6, false},
		"something in front":  {&fakeHCReader{get: hcGet(5, 9, "live", "")}, 5, false},
		"another root":        {&fakeHCReader{get: hcGet(8, 8, "live", "")}, 5, false},
		"hc does not respond": {&fakeHCReader{getErr: errors.New("down")}, 5, false},
	} {
		t.Run(name, func(t *testing.T) {
			panes := &fakeHCPanes{}
			// Cancelled, so a pane that is not free is not waited for.
			err := hcParkHost{hc: tc.hc, panes: panes}.Close(cancelled, "t7", tc.shell)
			if (len(panes.closed) == 1) != tc.closed || (err == nil) != tc.closed {
				t.Errorf("closed %v, err %v; want closed %v", panes.closed, err, tc.closed)
			}
		})
	}
}

// TestHCClose_NoTab: nothing was closed while the shell runs, so it must not
// read as closed; a terminal that ended needs nothing.
func TestHCClose_NoTab(t *testing.T) {
	pinProc(t, nil, nil)
	for state, wantErr := range map[string]bool{"live": true, "finished": false} {
		h := hcParkHost{hc: &fakeHCReader{get: hcGet(5, 5, state, "")}, panes: &fakeHCPanes{unlisted: true}}
		if err := h.Close(context.Background(), "t7", 5); (err != nil) != wantErr {
			t.Errorf("%s: err = %v", state, err)
		}
	}
}

func TestHerdrClose(t *testing.T) {
	pinProc(t, nil, nil)
	for name, tc := range map[string]struct {
		shell  int
		closed bool
	}{"same shell": {5, true}, "renumbered pane": {6, false}} {
		t.Run(name, func(t *testing.T) {
			closed := false
			run := &exec.FakeRunner{RunFunc: func(_ string, args []string) (string, error) {
				switch args[1] {
				case "get":
					return `{"result":{"pane":{"pane_id":"w1:p1"}}}`, nil
				case "process-info":
					return `{"result":{"process_info":{"foreground_process_group_id":5,"shell_pid":5,"foreground_processes":[{"pid":5}]}}}`, nil
				}
				closed = strings.Join(args, " ") == "pane close w1:p1"
				return "", nil
			}}
			err := herdrParkHost{SystemRestartEnv{runner: run}}.Close(context.Background(), "w1:p1", tc.shell)
			if closed != tc.closed || (err == nil) != tc.closed {
				t.Errorf("closed %v, err %v", closed, err)
			}
		})
	}
}

func TestReadChildPids(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no process table to read")
	}
	kids, err := readChildPids(os.Getppid())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k == os.Getpid() {
			return
		}
	}
	t.Fatalf("children of the parent = %v, want this process among them", kids)
}
