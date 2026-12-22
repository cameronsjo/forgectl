package pr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/tmux"
)

// fakeHost is an in-memory ReviewHost. Unlike tmux it can hold a finished
// review and can say it cannot tell. It counts what each method was asked.
type fakeHost struct {
	rows     []HostedReview
	started  []ReviewSpec
	shells   []string
	focused  []string
	ended    []string
	asked    []ReviewKey // every key Find or List was given
	startErr error
	listErr  error
	findErr  error
	endErr   error
	hang     bool // Find waits for ctx to end
	// targets counts Target calls, whose error targetErr is.
	targets   int
	onStart   func()
	puts      int
	targetErr error
	// onCheck answers Check.
	onCheck func() error
	// unseen names reviews recorded from a host process this one cannot see.
	// List says it cannot tell about one only when it is given the name with
	// the identity its record holds (ReviewHost.List).
	unseen []string
}

func (h *fakeHost) Check(context.Context) error {
	if h.onCheck != nil {
		return h.onCheck()
	}
	return nil
}

func (h *fakeHost) Target(context.Context) (string, error) {
	if h.targetErr != nil {
		return "", h.targetErr
	}
	h.targets++
	return testHcID(h.targets, true), nil
}

func (h *fakeHost) Start(_ context.Context, spec ReviewSpec) (HostedReview, error) {
	h.started = append(h.started, spec)
	if h.onStart != nil {
		h.onStart()
	}
	if h.startErr != nil {
		return HostedReview{}, h.startErr
	}
	row := h.put(spec.Name, StateLive)
	if target, err := ParseHcReviewID(spec.Target); err == nil {
		row.ID = startedHcID(target, row.Label)
		h.rows[len(h.rows)-1] = row
	}
	return row, nil
}

func (h *fakeHost) OpenShell(_ context.Context, name, dir string) error {
	h.shells = append(h.shells, name+" in "+dir)
	return nil
}

func (h *fakeHost) List(_ context.Context, known []ReviewKey) ([]HostedReview, error) {
	h.asked = append(h.asked, known...)
	rows := slices.Clone(h.rows)
	for _, key := range known {
		if key.ID != "" && slices.Contains(h.unseen, key.Name) {
			rows = append(rows, HostedReview{ID: key.ID, Name: key.Name, State: StateUnknown})
		}
	}
	return rows, h.listErr
}

func (h *fakeHost) Find(ctx context.Context, key ReviewKey) (HostedReview, error) {
	h.asked = append(h.asked, key)
	if h.hang {
		<-ctx.Done()
		return HostedReview{}, ctx.Err()
	}
	if h.findErr != nil {
		return HostedReview{}, h.findErr
	}
	if key.ID != "" && slices.Contains(h.unseen, key.Name) {
		return HostedReview{}, errReviewStateUnknown
	}
	for _, r := range h.rows {
		if r.Name == key.Name && (key.ID == "" || sameHcReview(r.ID, key.ID)) {
			return r, nil
		}
	}
	return HostedReview{}, ErrReviewGone
}

func (h *fakeHost) Focus(_ context.Context, r HostedReview) error {
	h.focused = append(h.focused, r.Name)
	return nil
}

func (h *fakeHost) End(_ context.Context, r HostedReview) error {
	if h.endErr != nil {
		return h.endErr
	}
	h.ended = append(h.ended, r.Name)
	h.rows = slices.DeleteFunc(h.rows, func(o HostedReview) bool { return o.ID == r.ID })
	return nil
}

func (h *fakeHost) put(name string, state ReviewState) HostedReview {
	h.puts++
	label := fmt.Sprintf("t%d", h.puts)
	r := HostedReview{ID: testHcID(1000+h.puts, false), Name: name, State: state, Label: label}
	h.rows = append(h.rows, r)
	return r
}

// testHcID is a herdr-core identity numbered n, pending or started.
func testHcID(n int, pending bool) string {
	id := "hc:hc-default-session:" + strings.Repeat("c", 64) + ":" + fmt.Sprintf("%032x", n)
	if pending {
		return id
	}
	return id + fmt.Sprintf(":t%d:%d", n, 1700000000000+n)
}

// startedHcID is the started form of a pending identity, at address.
func startedHcID(pending HcReviewID, address string) string {
	return pending.String() + ":" + address + ":1700000000000"
}

// sameHcReview reports whether a recorded identity, pending or not, names the
// started review id does.
func sameHcReview(id, recorded string) bool {
	a, aerr := ParseHcReviewID(id)
	b, berr := ParseHcReviewID(recorded)
	return aerr == nil && berr == nil && a.Ref.Tag() == b.Ref.Tag()
}

// hostClient builds a client on host whose runner fails the test on any tmux
// call: with another host supplied, nothing may reach tmux.
func hostClient(t *testing.T, host ReviewHost, opts ...Option) *Client {
	t.Helper()
	run := &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name == "tmux" {
			t.Errorf("tmux was called with another host in place: %v", args)
		}
		return "", nil
	}}
	// The tmux options come after the host on purpose: they must not undo it.
	return New(run, append([]Option{
		WithReviewHost(host), WithTmuxSession("ignored"), WithTmuxClient(tmux.New(run)),
		WithSessionsDir(t.TempDir()), WithFindingsDir(t.TempDir()),
		WithLockWait(time.Second), WithTTYCheck(func() bool { return false }),
		WithDispatchWait(func(context.Context) error { return nil }),
	}, opts...)...)
}

// seedActive records an active review of ref and puts it on host in state.
func seedActive(t *testing.T, c *Client, host *fakeHost, ref Ref, state ReviewState) (path, workspace, id string) {
	t.Helper()
	row := host.put(mustWindowName(t, ref), state)
	workspace = fakeWorkspace(t)
	path, err := writeBreadcrumb(c.SessionsDir(), ref, Breadcrumb{
		Workspace: workspace, Ref: ref.String(), Agent: "claude", CreatedAt: time.Now().UTC(),
		Version: breadcrumbVersion, Phase: PhaseActive, Revision: 1, WindowID: row.ID, TerminalHost: terminalHostHc,
	})
	if err != nil {
		t.Fatalf("seed active record: %v", err)
	}
	return path, workspace, row.ID
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestHostLifecycle_LaunchOpenAttachTeardown(t *testing.T) {
	fakeClaude(t)
	host := &fakeHost{}
	c := hostClient(t, host, WithWindowEnv(func() ([]string, error) { return []string{"HTTPS_PROXY=http://p:1"}, nil }))
	ctx := context.Background()
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	name := mustWindowName(t, ref)
	sess := launchSession(t, c, ref)

	dispatch, err := c.Launch(ctx, sess, config.Config{})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	spec := host.started[0]
	if spec.Name != name || spec.Dir != sess.Workspace || !strings.HasSuffix(spec.Command[0], "claude") {
		t.Errorf("spec = %q in %q running %q, want the review name, the workspace and claude itself", spec.Name, spec.Dir, spec.Command[0])
	}
	if !slices.Contains(spec.Env, "HTTPS_PROXY=http://p:1") || len(spec.Unset) == 0 {
		t.Errorf("Env = %v, Unset = %v; want the window env, and the unsets as names", spec.Env, spec.Unset)
	}
	if bc := readRecord(t, sess.Path); bc.Phase != PhaseActive || bc.WindowID != host.rows[0].ID {
		t.Errorf("record = %s %q, want active with the host's identity", bc.Phase, bc.WindowID)
	}
	if gone, err := c.VerifyDispatched(ctx, []Dispatch{dispatch}); err != nil || len(gone) != 0 {
		t.Errorf("VerifyDispatched = (%v, %v), want running", gone, err)
	}
	if n, ok := c.LiveReviews(ctx); !ok || n != 1 {
		t.Errorf("LiveReviews = (%d, %v), want (1, true)", n, ok)
	}

	if err := c.Open(ctx, sess.Path); err != nil || len(host.shells) != 1 || strings.HasPrefix(host.shells[0], name) {
		t.Errorf("Open = %v, shells = %v; want one shell under its own name", err, host.shells)
	}
	if err := c.Attach(ctx, sess.Path); err != nil || !slices.Equal(host.focused, []string{name}) {
		t.Errorf("Attach = %v, focused = %v", err, host.focused)
	}
	host.asked = nil
	if err := c.Teardown(ctx, sess.Path); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if !slices.Equal(host.asked, []ReviewKey{{Name: name, ID: dispatch.WindowID}}) {
		t.Errorf("Teardown asked for %v, want the review by name with its recorded identity", host.asked)
	}
	if !slices.Equal(host.ended, []string{name}) || exists(sess.Path) || exists(sess.Workspace) {
		t.Errorf("ended = %v, record left = %v, workspace left = %v", host.ended, exists(sess.Path), exists(sess.Workspace))
	}
}

// TestHostStart_FailureKeepsTheReviewDirsUnlessNothingStarted: a review that
// may be running still uses the private dirs beside its workspace.
func TestHostStart_FailureKeepsTheReviewDirsUnlessNothingStarted(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		keep bool
	}{
		{"may have started", errors.New("lost the answer"), true},
		{"not started", &hostError{verdict: ErrReviewNotStarted, cause: errors.New("no session")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeClaude(t)
			host := &fakeHost{startErr: tc.err}
			c := hostClient(t, host)
			sess := launchSession(t, c, Ref{Owner: "o", Repo: "r", Number: 1})
			if _, err := c.Launch(context.Background(), sess, config.Config{}); !errors.Is(err, tc.err) {
				t.Fatalf("Launch = %v, want %v", err, tc.err)
			}
			cmd := host.started[0].Command
			settings := cmd[slices.Index(cmd, "--settings")+1]
			if exists(settings) != tc.keep {
				t.Errorf("settings file kept = %v, want %v", !tc.keep, tc.keep)
			}
			if p := readRecord(t, sess.Path).Phase; p != PhaseNeedsRepair {
				t.Errorf("phase = %q, want needs-repair", p)
			}
		})
	}
}

func TestHostFinished_HoldsNoSlotAndTeardownEndsIt(t *testing.T) {
	host := &fakeHost{}
	c := hostClient(t, host)
	ctx := context.Background()
	var paths []string
	for n := 1; n <= 4; n++ {
		path, _, _ := seedActive(t, c, host, Ref{Owner: "o", Repo: "r", Number: n}, StateFinished)
		paths = append(paths, path)
	}
	if _, live, free, ok := c.Admit(ctx, 4); !ok || live != 0 || free != 4 {
		t.Errorf("Admit = live %d, free %d, ok %v; want four finished reviews to leave four free", live, free, ok)
	}
	if n, ok := c.LiveReviews(ctx); !ok || n != 0 {
		t.Errorf("LiveReviews = (%d, %v), want (0, true)", n, ok)
	}
	if err := c.Attach(ctx, paths[0]); err != nil {
		t.Errorf("Attach to a finished review = %v, want it shown", err)
	}
	if err := c.Teardown(ctx, paths[0]); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	if len(host.ended) != 1 || len(host.rows) != 3 || exists(paths[0]) {
		t.Errorf("ended = %v with %d left, record left = %v; want the terminal ended before the record goes", host.ended, len(host.rows), exists(paths[0]))
	}
}

// TestHostFinished_DoesNotStandInForANewLaunch: a leftover finished review
// shares its name with a new launch of the same PR, whose record must go on
// holding its slot.
func TestHostFinished_DoesNotStandInForANewLaunch(t *testing.T) {
	host := &fakeHost{}
	c := hostClient(t, host)
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	host.put(mustWindowName(t, ref), StateFinished)
	seedPhaseRecord(t, c, ref, PhasePreparing, "")
	if _, live, _, ok := c.Admit(context.Background(), 4); !ok || live != 1 {
		t.Errorf("Admit = live %d, ok %v; want the preparing record counted", live, ok)
	}
}

func TestHostVerifyDispatched_FinishedAndUnknown(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	for state, wantGone := range map[ReviewState]int{StateLive: 0, StateFinished: 1, StateGone: 1, StateUnknown: -1} {
		host := &fakeHost{}
		c := hostClient(t, host)
		row := host.put(mustWindowName(t, ref), state)
		gone, err := c.VerifyDispatched(context.Background(), []Dispatch{{Ref: ref, WindowID: row.ID}})
		if wantGone < 0 {
			if err == nil || gone != nil {
				t.Errorf("state %d: (%v, %v), want an error and nothing reported gone", state, gone, err)
			}
			continue
		}
		if err != nil || len(gone) != wantGone {
			t.Errorf("state %d: (%v, %v), want %d not running", state, gone, err, wantGone)
		}
	}
}

// TestHostUnsettled_TeardownRemovesNothingAndParks covers every way a host can
// fail to say "gone".
func TestHostUnsettled_TeardownRemovesNothingAndParks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		set    func(*fakeHost)
		want   error
		reason string
	}{
		{"find failed", func(h *fakeHost) { h.findErr = errors.New("no answer") }, ErrWindowStateUnreadable, terminalUnreadableReason},
		{"state unknown", func(h *fakeHost) { h.rows[0].State = StateUnknown }, ErrWindowStateUnreadable, terminalUnreadableReason},
		{"host exited", func(h *fakeHost) { h.findErr = ErrReviewHostExited }, ErrWindowStateUnreadable, terminalUnreadableReason},
		{"ambiguous", func(h *fakeHost) { h.findErr = ErrReviewAmbiguous }, ErrReviewAmbiguous, terminalAmbiguousReason},
		{"end failed", func(h *fakeHost) { h.endErr = errors.New("refused") }, ErrWindowStateUnreadable, "(t1) may still be running"},
		{"hung", func(h *fakeHost) { h.hang = true }, ErrWindowKillTimedOut, terminalKillTimeoutReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shrinkLockedTmuxBudget(t, 50*time.Millisecond)
			host := &fakeHost{}
			c := hostClient(t, host)
			path, ws, id := seedActive(t, c, host, Ref{Owner: "o", Repo: "r", Number: 1}, StateLive)
			tc.set(host)
			if err := c.Teardown(context.Background(), path); !errors.Is(err, tc.want) {
				t.Fatalf("Teardown = %v, want %v", err, tc.want)
			}
			if len(host.ended) != 0 || !exists(ws) {
				t.Errorf("ended = %v, workspace kept = %v; want nothing removed", host.ended, exists(ws))
			}
			if bc := readRecord(t, path); bc.Phase != PhaseNeedsRepair || bc.WindowID != id || !strings.Contains(bc.RepairReason, tc.reason) {
				t.Errorf("record = %s %q, want needs-repair naming %q", bc.Phase, bc.RepairReason, tc.reason)
			}
		})
	}
}

func TestHostGone_TeardownSettles(t *testing.T) {
	for name, set := range map[string]func(*fakeHost){
		"not found":       func(h *fakeHost) { h.rows = nil },
		"state gone":      func(h *fakeHost) { h.rows[0].State = StateGone },
		"gone when ended": func(h *fakeHost) { h.endErr = ErrReviewGone },
	} {
		t.Run(name, func(t *testing.T) {
			host := &fakeHost{}
			c := hostClient(t, host)
			path, ws, _ := seedActive(t, c, host, Ref{Owner: "o", Repo: "r", Number: 1}, StateLive)
			set(host)
			if err := c.Teardown(context.Background(), path); err != nil || exists(path) || exists(ws) {
				t.Errorf("Teardown = %v, record left = %v, workspace left = %v", err, exists(path), exists(ws))
			}
		})
	}
}

// TestHostRemovalGates_RequireGone: repair and prune drop a record only when
// the host says gone. Finished and could-not-tell both keep it.
func TestHostRemovalGates_RequireGone(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	id := testHcID(1, false)
	raw := []byte(`{"ref":"o/r#1","version":3,"phase":"active","revision":4,"terminalHost":"hc","windowId":"` + id + `"}` + "\n")
	put := func(h *fakeHost, state ReviewState) {
		h.put(mustWindowName(t, ref), state)
		h.rows[len(h.rows)-1].ID = id
	}
	repair := func(opts RepairOpts) func(*testing.T, *Client, string) error {
		return func(_ *testing.T, c *Client, path string) error {
			opts.Record, opts.Apply, opts.Yes = path, true, true
			_, err := c.Repair(context.Background(), opts)
			return err
		}
	}
	record := func(t *testing.T, c *Client) string {
		path, err := writeBreadcrumb(c.SessionsDir(), ref, Breadcrumb{
			Workspace: filepath.Join(os.TempDir(), sandboxPrefix+"already-gone"), Ref: ref.String(), Agent: "claude",
			CreatedAt: time.Now().UTC(), Version: breadcrumbVersion, Phase: PhaseNeedsRepair, Revision: 1,
			RepairReason: "parked", WindowID: id, TerminalHost: terminalHostHc,
		})
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	arms := []struct {
		name string
		seed func(*testing.T, *Client) string
		run  func(*testing.T, *Client, string) error
	}{
		{"rollback", record, repair(RepairOpts{Rollback: true})},
		{"forget", record, repair(RepairOpts{ForgetIfAbsent: true})},
		{"set aside", func(t *testing.T, c *Client) string {
			path := filepath.Join(c.SessionsDir(), "o-r-1-1.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}, repair(RepairOpts{ForgetIfAbsent: true})},
		{"prune", func(t *testing.T, c *Client) string {
			return seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, raw)
		}, func(t *testing.T, c *Client, _ string) error {
			report, err := c.Prune(context.Background(), defaultPruneOpts())
			if err != nil {
				t.Fatalf("Prune: %v", err)
			}
			if item := report.Items[0]; item.Outcome != pruneOutcomeRemoved {
				return errors.New(item.Reason)
			}
			return nil
		}},
	}
	hosts := []struct {
		name string
		set  func(*fakeHost)
		want string // in the refusal; "" means the record goes
	}{
		{"gone", func(*fakeHost) {}, ""},
		{"live", func(h *fakeHost) { put(h, StateLive) }, "review terminal"},
		{"finished", func(h *fakeHost) { put(h, StateFinished) }, finishedTerminalRemains},
		{"unknown", func(h *fakeHost) { put(h, StateUnknown) }, "could not say"},
		{"unknown beside finished", func(h *fakeHost) {
			put(h, StateUnknown)
			put(h, StateFinished)
		}, "could not say"},
		{"list failed", func(h *fakeHost) { h.listErr = errors.New("no answer"); h.findErr = h.listErr }, "could not say"},
		{"host exited", func(h *fakeHost) { h.listErr = ErrReviewHostExited; h.findErr = h.listErr }, "could not say"},
	}
	for _, arm := range arms {
		for _, hs := range hosts {
			t.Run(arm.name+"/"+hs.name, func(t *testing.T) {
				host := &fakeHost{}
				c := hostClient(t, host)
				path := arm.seed(t, c)
				hs.set(host)
				err := arm.run(t, c, path)
				if hs.want == "" {
					if err != nil || exists(path) {
						t.Errorf("err = %v, record left = %v; want it removed", err, exists(path))
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), hs.want) || !exists(path) {
					t.Errorf("err = %v, record kept = %v; want a refusal containing %q", err, exists(path), hs.want)
				}
			})
		}
	}
}

// unseenActive records an active review of ref that host cannot see: it has
// no row for it, and answers StateUnknown only when handed its identity.
func unseenActive(t *testing.T, c *Client, host *fakeHost, ref Ref) (path, id string) {
	t.Helper()
	path, _, id = seedActive(t, c, host, ref, StateLive)
	host.rows = nil
	host.unseen = []string{mustWindowName(t, ref)}
	return path, id
}

func TestHostUnknown_CountsAndIsNeverListedAsGone(t *testing.T) {
	ref := Ref{Owner: "o", Repo: "r", Number: 1}
	ctx := context.Background()

	t.Run("slot count", func(t *testing.T) {
		host := &fakeHost{}
		c := hostClient(t, host)
		unseenActive(t, c, host, ref)
		if _, live, _, ok := c.Admit(ctx, 4); !ok || live != 1 {
			t.Errorf("Admit = live %d, ok %v; want a review that may be running counted", live, ok)
		}
		host.listErr = errors.New("no answer")
		if _, _, _, ok := c.Admit(ctx, 4); ok {
			t.Error("Admit granted slots on a host it could not read")
		}
	})

	t.Run("pr list", func(t *testing.T) {
		host := &fakeHost{}
		c := hostClient(t, host)
		unseenActive(t, c, host, ref)
		records, _, err := c.List(ctx)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if states, _ := c.WindowsLiveForListing(ctx, records); states[records[0].Path()] != StateUnknown {
			t.Errorf("WindowsLiveForListing = %v, want could not tell", states)
		}
	})

	// An active record is not inspected itself. A parked record of the same PR
	// is, for its own review: unknown while the host cannot see that one, and not
	// running when it holds no identity, which proves it started nothing.
	t.Run("repair inspect", func(t *testing.T) {
		host := &fakeHost{}
		c := hostClient(t, host)
		unseenActive(t, c, host, ref)
		unseen := seedHc(t, c, ref, PhaseNeedsRepair, "", testHcID(7, false))
		neverStarted := seedHc(t, c, ref, PhaseNeedsRepair, "", "")
		report, err := c.Repair(ctx, RepairOpts{})
		if err != nil || len(report.Items) != 2 {
			t.Fatalf("Repair = (%+v, %v), want the two parked records", report.Items, err)
		}
		for _, item := range report.Items {
			switch live := item.WindowLive; item.RecordPath {
			case unseen:
				if live != nil {
					t.Errorf("WindowLive = %v, want unknown", *live)
				}
			case neverStarted:
				if live == nil || *live {
					t.Errorf("WindowLive = %v for a review that never started, want not running", live)
				}
			}
		}
	})

	// A record a newer build wrote: unreadable here, with an identity that
	// still can be read.
	aside := func(id string) []byte {
		raw, err := json.Marshal(map[string]any{"ref": ref.String(), "version": 3, "phase": "active", "revision": 4, "windowId": id, "terminalHost": "hc"})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	t.Run("prune", func(t *testing.T) {
		host := &fakeHost{unseen: []string{mustWindowName(t, ref)}}
		c := hostClient(t, host)
		id := testHcID(1, false)
		first := seedAside(t, c, "o-r-1-1.json", 60*24*time.Hour, aside(id))
		// A second record of the same PR with no identity must not hide the first's.
		second := seedAside(t, c, "o-r-1-2.json", 60*24*time.Hour, []byte(`{"ref":"o/r#1","version":3,"terminalHost":"hc"}`))
		if _, err := c.Prune(ctx, defaultPruneOpts()); err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if !exists(first) || !exists(second) {
			t.Errorf("records left = %v, %v; want nothing removed", exists(first), exists(second))
		}
	})
	t.Run("set aside", func(t *testing.T) {
		host := &fakeHost{unseen: []string{mustWindowName(t, ref)}}
		c := hostClient(t, host)
		path := filepath.Join(c.SessionsDir(), "o-r-1-1.json")
		if err := os.WriteFile(path, aside(testHcID(1, false)), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := c.Repair(ctx, RepairOpts{Record: path, Apply: true, Yes: true, ForgetIfAbsent: true})
		if err == nil || !exists(path) {
			t.Errorf("err = %v, record kept = %v; want a refusal", err, exists(path))
		}
	})
}

// TestTmuxVerdict pins which tmux errors carry which verdict, that each keeps
// its own text and cause, and that the rest stay unclassified, which callers
// read as "could not tell".
func TestTmuxVerdict(t *testing.T) {
	verdicts := []error{ErrReviewGone, ErrReviewAmbiguous, ErrReviewHostExited, ErrReviewNotStarted}
	for _, tc := range []struct {
		cause     error
		find, end error
	}{
		{tmux.ErrObjectGone, ErrReviewGone, ErrReviewGone},
		{tmux.ErrSessionNotFound, ErrReviewGone, ErrReviewGone},
		{tmux.ErrGenerationChanged, nil, ErrReviewGone},
		{tmux.ErrAmbiguousWindow, ErrReviewAmbiguous, ErrReviewAmbiguous},
		{tmux.ErrServerExited, ErrReviewHostExited, ErrReviewHostExited},
		{tmux.ErrServerUnreadable, nil, nil},
		{tmux.ErrSelectorChanged, nil, nil},
		{tmux.ErrWrongParent, nil, nil},
		{tmux.ErrNoServer, nil, nil},
		{context.DeadlineExceeded, nil, nil},
	} {
		for want, gone := range map[*error]func(error) bool{&tc.find: windowConfirmedAbsent, &tc.end: windowGoneAtKill} {
			wrapped := fmt.Errorf("tmux: %w", tc.cause)
			got := tmuxVerdict(wrapped, gone)
			if got.Error() != wrapped.Error() || !errors.Is(got, tc.cause) {
				t.Errorf("%v: got %v, want its text and cause kept", tc.cause, got)
			}
			for _, v := range verdicts {
				if errors.Is(got, v) != (v == *want) {
					t.Errorf("%v: errors.Is(%v) = %v", tc.cause, v, errors.Is(got, v))
				}
			}
		}
	}
	if tmuxVerdict(nil, windowGoneAtKill) != nil {
		t.Error("a nil error got a verdict")
	}
}

// TestTmuxRecord_DecodesAndEncodesUnchanged pins the bytes of an active record
// as builds before the host interface wrote them.
func TestTmuxRecord_DecodesAndEncodesUnchanged(t *testing.T) {
	const onDisk = `{
  "workspace": "/tmp/forgectl-workflow-1",
  "ref": "o/r#1",
  "agent": "claude",
  "createdAt": "2026-09-12T00:00:00Z",
  "version": 2,
  "phase": "active",
  "revision": 4,
  "windowId": "4677\u001f1786644304\u001f@1"
}
`
	bc, err := decodeBreadcrumb([]byte(onDisk))
	if err != nil {
		t.Fatal(err)
	}
	if err := validateBreadcrumbRecord(bc); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if want := "4677\x1f1786644304\x1f@1"; bc.WindowID != want {
		t.Errorf("WindowID = %q, want %q", bc.WindowID, want)
	}
	out, err := encodeBreadcrumb(bc)
	if err != nil || string(out) != onDisk {
		t.Errorf("re-encoded (%v):\n%s\nwant:\n%s", err, out, onDisk)
	}
}
