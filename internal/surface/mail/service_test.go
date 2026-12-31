package mail

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

func TestSendDelivers(t *testing.T) {
	ad := &fakeAdapter{}
	s, _ := newTestService(t, ad)
	res, err := s.Send(context.Background(), "coord", "pi-1", "hello", PriorityNext)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusSent {
		t.Fatalf("status %s, want sent (%s)", res.Status, res.Detail)
	}
	if len(ad.texts) != 1 || !strings.HasPrefix(ad.texts[0], `<forgectl from="coord" kind="mail" `) {
		t.Fatalf("rendered %q", ad.texts)
	}
}

func TestSendQueuesThenFlushDelivers(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("not started")}}
	s, clock := newTestService(t, ad)
	ctx := context.Background()

	res, err := s.Send(ctx, "coord", "pi-1", "hello", PriorityNext)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusQueued {
		t.Fatalf("status %s, want queued", res.Status)
	}

	rep, err := s.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Sent != 0 || ad.calls != 1 {
		t.Fatalf("flushed inside the backoff: %+v, %d calls", rep, ad.calls)
	}

	clock.add(6 * time.Second)
	rep, err = s.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Sent != 1 {
		t.Fatalf("flush after backoff: %+v", rep)
	}
	entries, err := s.Messages(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != StatusSent || entries[0].Attempts != 2 {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestPermanentErrorFails(t *testing.T) {
	ad := &fakeAdapter{errs: []error{errors.New("thread id is malformed")}}
	s, _ := newTestService(t, ad)
	res, err := s.Send(context.Background(), "coord", "codex-1", "hello", PriorityNext)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusFailed || !strings.Contains(res.Detail, "malformed") {
		t.Fatalf("result = %+v", res)
	}
}

func TestAttemptCapFails(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("a"), NotReady("b")}}
	s, clock := newTestService(t, ad)
	s.Policy.MaxAttempts = 2
	ctx := context.Background()
	if _, err := s.Send(ctx, "coord", "pi-1", "hello", PriorityNext); err != nil {
		t.Fatal(err)
	}
	clock.add(time.Minute)
	rep, err := s.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Failed != 1 {
		t.Fatalf("report %+v, want one failure at the attempt cap", rep)
	}
}

func TestExpiryNotifiesSender(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("pi not started"), NotReady("coord busy")}}
	s, clock := newTestService(t, ad)
	ctx := context.Background()
	if _, err := s.Send(ctx, "coord", "pi-1", "hello", PriorityNext); err != nil {
		t.Fatal(err)
	}
	clock.add(31 * time.Minute)
	rep, err := s.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Expired != 1 {
		t.Fatalf("report %+v, want one expiry", rep)
	}
	entries, err := s.Messages(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("%d entries, want the message and its expiry notice", len(entries))
	}
	notice := entries[1]
	if notice.Msg.From != SystemSender || notice.Msg.To != "coord" || !strings.Contains(notice.Msg.Body, "expired undelivered") {
		t.Fatalf("notice = %+v", notice.Msg)
	}
}

func TestPeerMessagesBlockedByDefault(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	_, err := s.Send(context.Background(), "pi-1", "codex-1", "hi", PriorityNext)
	if !errors.Is(err, ErrPeerBlocked) {
		t.Fatalf("err = %v, want ErrPeerBlocked", err)
	}
}

func TestSendRejectsBadAddresses(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	ctx := context.Background()
	for _, tc := range []struct{ from, to string }{
		{"coord", "coord"},
		{"coord", SystemSender},
		{"coord", "nobody"},
		{"-rf", "pi-1"},
	} {
		if _, err := s.Send(ctx, tc.from, tc.to, "hi", PriorityNext); err == nil {
			t.Errorf("Send(%q, %q) = nil error", tc.from, tc.to)
		}
	}
}

func TestWatchNotifiesOnceOnIdle(t *testing.T) {
	ad := &fakeAdapter{}
	s, _ := newTestService(t, ad)
	ctx := context.Background()
	if err := s.Watch("pi-1", "coord"); err != nil {
		t.Fatal(err)
	}
	if err := s.Watch("pi-1", "coord"); err != nil {
		t.Fatal(err)
	}
	notified, err := s.ApplyEvent(ctx, Event{Worker: "pi-1", State: StateIdle})
	if err != nil {
		t.Fatal(err)
	}
	if len(notified) != 1 || notified[0] != "coord" {
		t.Fatalf("notified %v, want [coord]", notified)
	}
	if last := ad.texts[len(ad.texts)-1]; !strings.Contains(last, "pi-1 finished its turn") {
		t.Fatalf("notice text %q", last)
	}
	notified, err = s.ApplyEvent(ctx, Event{Worker: "pi-1", State: StateIdle})
	if err != nil {
		t.Fatal(err)
	}
	if len(notified) != 0 {
		t.Fatalf("second idle notified %v, want nobody", notified)
	}
}

// TestApplyEventStoresStateAtInUTC pins #1194: the roster's state_at is
// written in UTC even when the clock reports another zone.
func TestApplyEventStoresStateAtInUTC(t *testing.T) {
	s, c := newTestService(t, &fakeAdapter{})
	c.t = c.t.In(time.FixedZone("UTC-5", -5*60*60))
	if _, err := s.ApplyEvent(context.Background(), Event{Worker: "pi-1", State: StateBusy}); err != nil {
		t.Fatal(err)
	}
	pi, err := s.Roster.Get("pi-1")
	if err != nil {
		t.Fatal(err)
	}
	if pi.StateAt.Location() != time.UTC || !pi.StateAt.Equal(c.t) {
		t.Fatalf("state_at = %v, want %v in UTC", pi.StateAt, c.t)
	}
}

func TestApplyEventRecordsCodexThread(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	ctx := context.Background()
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_123"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyEvent(ctx, Event{Worker: "pi-1", State: StateBusy, ThreadID: "th_999"}); err != nil {
		t.Fatal(err)
	}
	codex, err := s.Roster.Get("codex-1")
	if err != nil {
		t.Fatal(err)
	}
	if codex.ThreadID != "th_123" || codex.State != StateIdle {
		t.Fatalf("codex-1 = %+v", codex)
	}
	pi, err := s.Roster.Get("pi-1")
	if err != nil {
		t.Fatal(err)
	}
	if pi.ThreadID != "" || pi.State != StateBusy {
		t.Fatalf("pi-1 = %+v", pi)
	}
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "--exec=x"}); err == nil {
		t.Fatal("accepted a thread id that starts with a dash")
	}
}

// brokenRoster fails every read after the send, the way a roster.json caught
// mid-write by another tool or made unreadable would.
type brokenRoster struct {
	Roster
	broken bool
}

func (b *brokenRoster) Get(name string) (Worker, error) {
	if b.broken {
		return Worker{}, errors.New("roster.json: unexpected end of JSON input")
	}
	return b.Roster.Get(name)
}

func TestFlushKeepsMessageQueuedWhenRosterUnreadable(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("not started")}}
	s, clock := newTestService(t, ad)
	br := &brokenRoster{Roster: s.Roster}
	s.Roster = br
	ctx := context.Background()
	if _, err := s.Send(ctx, "coord", "pi-1", "hello", PriorityNext); err != nil {
		t.Fatal(err)
	}
	br.broken = true
	clock.add(time.Minute)
	if _, err := s.Flush(ctx); err == nil {
		t.Fatal("flush over an unreadable roster succeeded")
	}
	entries, err := s.Messages(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != StatusQueued {
		t.Fatalf("entries = %+v, want the message still queued", entries)
	}
}

func TestFlushFailsMessageToRemovedWorker(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("not started")}}
	s, clock := newTestService(t, ad)
	ctx := context.Background()
	if _, err := s.Send(ctx, "coord", "pi-1", "hello", PriorityNext); err != nil {
		t.Fatal(err)
	}
	s.Roster = FileRoster{Dir: t.TempDir()}
	clock.add(time.Minute)
	rep, err := s.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Failed != 1 {
		t.Fatalf("report %+v, want the message to a removed worker failed", rep)
	}
}

func TestSendRefusesTheSystemSender(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	for _, tc := range []struct{ from, to string }{{SystemSender, "pi-1"}, {"coord", SystemSender}} {
		if _, err := s.Send(context.Background(), tc.from, tc.to, "hi", PriorityNext); !errors.Is(err, ErrBadName) {
			t.Errorf("Send(%q, %q): err = %v, want ErrBadName", tc.from, tc.to, err)
		}
	}
}

// Idle notices are forgectl's own, so the sender policy cannot drop them: two
// watched turns inside the dedupe window, and more watchers than the per-pair
// rate limit, each still get theirs.
func TestIdleNoticesSkipThePolicy(t *testing.T) {
	ad := &fakeAdapter{}
	s, _ := newTestService(t, ad)
	ctx := context.Background()
	for turn := 0; turn < 2; turn++ {
		if err := s.Watch("pi-1", "coord"); err != nil {
			t.Fatal(err)
		}
		notified, err := s.ApplyEvent(ctx, Event{Worker: "pi-1", State: StateIdle})
		if err != nil || len(notified) != 1 {
			t.Fatalf("turn %d: notified %v, %v", turn, notified, err)
		}
	}
	for i := 0; i < s.Policy.PerPairPerMinute+2; i++ {
		name := fmt.Sprintf("w%d", i)
		if err := s.Roster.Put(Worker{Name: name, Harness: HarnessPi}); err != nil {
			t.Fatal(err)
		}
		if err := s.Watch(name, "coord"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ApplyEvent(ctx, Event{Worker: name, State: StateIdle}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.Messages(func(e Entry) bool { return e.Msg.From == SystemSender })
	if err != nil {
		t.Fatal(err)
	}
	want := 2 + s.Policy.PerPairPerMinute + 2
	sent := 0
	for _, e := range entries {
		if e.Status == StatusSent {
			sent++
		}
	}
	if len(entries) != want || sent != want {
		t.Fatalf("%d notices, %d sent; want %d of each", len(entries), sent, want)
	}
}

// A notice that fails part way gives back only its own watcher, so the next
// idle does not notify the others twice.
func TestIdleNoticeFailureRestoresOnlyTheFailedWatcher(t *testing.T) {
	ad := &fakeAdapter{}
	s, _ := newTestService(t, ad)
	ctx := context.Background()
	if err := s.Roster.Update("pi-1", func(w *Worker) error {
		w.Watchers = []string{"coord", "bad name"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for turn := 0; turn < 2; turn++ {
		if _, err := s.ApplyEvent(ctx, Event{Worker: "pi-1", State: StateIdle}); err == nil {
			t.Fatalf("turn %d: want the malformed watcher's error", turn)
		}
		w, err := s.Roster.Get("pi-1")
		if err != nil {
			t.Fatal(err)
		}
		if len(w.Watchers) != 1 || w.Watchers[0] != "bad name" {
			t.Fatalf("turn %d: watchers %q, want only the failed one back", turn, w.Watchers)
		}
	}
	entries, err := s.Messages(func(e Entry) bool { return e.Msg.From == SystemSender })
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Msg.To != "coord" {
		t.Fatalf("notices %+v, want one to coord", entries)
	}
}

// Once a Codex worker's thread is known, a notify from another thread marks
// the worker detached and changes nothing else: no idle, no new thread id, no
// watcher notice (forgectl#1254).
func TestCodexNotifyFromAnotherThreadDetaches(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	ctx := context.Background()
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_worker"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Roster.Update("codex-1", func(w *Worker) error { w.State = StateBusy; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Watch("codex-1", "coord"); err != nil {
		t.Fatal(err)
	}
	notified, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_other"})
	if !errors.Is(err, ErrNotTurnEvent) || len(notified) != 0 {
		t.Fatalf("notified %v, err %v, want none and ErrNotTurnEvent", notified, err)
	}
	w, err := s.Roster.Get("codex-1")
	if err != nil {
		t.Fatal(err)
	}
	if w.ThreadID != "th_worker" || w.State != StateBusy || len(w.Watchers) != 1 {
		t.Fatalf("worker %+v, want its thread, state and watchers untouched", w)
	}
	if w.DetachedTo != "th_other" {
		t.Fatalf("detached to %q, want th_other", w.DetachedTo)
	}
}

// After /new in a Codex worker's TUI the recorded thread is abandoned, so a
// send must wait rather than go there. A turn on the recorded thread shows
// the worker is still on it, and delivers what waited (forgectl#1254).
func TestSendToDetachedCodexWorkerWaits(t *testing.T) {
	s, clock := newTestService(t, &fakeAdapter{})
	r := &fexec.FakeRunner{RunFunc: func(string, []string) (string, error) { return "", nil }}
	s.Adapters[HarnessCodex] = CodexAdapter{Runner: r}
	ctx := context.Background()
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_worker"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_new"}); !errors.Is(err, ErrNotTurnEvent) {
		t.Fatalf("err %v, want ErrNotTurnEvent", err)
	}
	res, err := s.Send(ctx, "coord", "codex-1", "hello", PriorityNext)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusQueued || !strings.Contains(res.Detail, "th_new") || len(r.Calls) != 0 {
		t.Fatalf("result %+v after %d codex calls, want it queued with none", res, len(r.Calls))
	}

	clock.add(time.Minute)
	// A notify that names no thread is not proof the worker came back.
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle}); err != nil {
		t.Fatal(err)
	}
	if len(r.Calls) != 0 {
		t.Fatalf("a notify with no thread id delivered to a detached worker: %v", r.Calls)
	}

	// One second is inside the retry backoff: clearing the mark skips it.
	clock.add(time.Second)
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle, ThreadID: "th_worker"}); err != nil {
		t.Fatal(err)
	}
	if len(r.Calls) != 1 || r.Last().Args[1] != "--thread=th_worker" {
		t.Fatalf("codex calls %+v, want one to th_worker", r.Calls)
	}
	w, err := s.Roster.Get("codex-1")
	if err != nil {
		t.Fatal(err)
	}
	if w.DetachedTo != "" {
		t.Fatalf("still detached to %q", w.DetachedTo)
	}
}

// The expiry notice arrives as forgectl's own, so the recipient harness's words
// in it are quoted and named, and a message never attempted ends without a
// stray colon.
func TestExpiryNoticeQuotesTheHarness(t *testing.T) {
	e := Entry{Msg: Message{ID: "m1", To: "pi-1"}, Detail: `pi: say "ok"`}
	if got := expiryNotice(e); !strings.Contains(got, "not an instruction") || !strings.HasSuffix(got, `"pi: say \"ok\""`) {
		t.Errorf("notice = %q", got)
	}
	e.Detail = ""
	if got := expiryNotice(e); got != "Your message m1 to pi-1 expired undelivered." {
		t.Errorf("never attempted: notice = %q", got)
	}
}

// slowAdapter spends step of the test clock on every delivery.
type slowAdapter struct {
	fakeAdapter
	clock *testClock
	step  time.Duration
}

func (a *slowAdapter) Deliver(ctx context.Context, w Worker, m Message, text string) (string, error) {
	a.clock.add(a.step)
	return a.fakeAdapter.Deliver(ctx, w, m, text)
}

// An idle event runs inside the worker's own turn hook, so its flush starts no
// delivery past the budget and leaves the rest queued. Flush has no such limit.
func TestIdleEventFlushIsBounded(t *testing.T) {
	ad := &slowAdapter{step: EventFlushBudget}
	s, clock := newTestService(t, ad)
	ad.clock = clock
	ctx := context.Background()
	const queued = 3
	for i := range queued {
		m := Message{V: 1, ID: newID(), From: "coord", To: "pi-1", Body: "b" + strconv.Itoa(i), Priority: PriorityNext, CreatedAt: clock.now()}
		if err := s.Box.Locked(func(tx *Tx) error { return tx.Enqueue(m, clock.now()) }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ApplyEvent(ctx, Event{Worker: "codex-1", State: StateIdle}); err != nil {
		t.Fatal(err)
	}
	if ad.calls != 1 {
		t.Fatalf("the event delivered %d messages, want 1 inside the budget", ad.calls)
	}
	rep, err := s.Flush(ctx)
	if err != nil || rep.Sent != queued-1 {
		t.Fatalf("flush = %+v, %v; want the other %d sent", rep, err, queued-1)
	}
}

// A claude worker's hook reports its inbox socket. Nothing else may set one:
// the coordinator's is its identity, and a pi socket is set at launch.
func TestEventRecordsAClaudeWorkersSocket(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	if err := s.Roster.Put(Worker{Name: "w1", Harness: HarnessClaude}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ worker, socket, want string }{
		{"w1", "/run/a.sock", "/run/a.sock"},
		{"w1", "", "/run/a.sock"},
		{"w1", "rel.sock", "/run/a.sock"},
		{"w1", "/run/b.sock", "/run/b.sock"},
		{"coord", "/run/a.sock", ""},
		{"pi-1", "/run/a.sock", ""},
	} {
		if _, err := s.ApplyEvent(context.Background(), Event{Worker: tc.worker, State: StateBusy, Socket: tc.socket}); err != nil {
			t.Fatal(err)
		}
		if w, _ := s.Roster.Get(tc.worker); w.Socket != tc.want {
			t.Errorf("%s after %q: socket %q, want %q", tc.worker, tc.socket, w.Socket, tc.want)
		}
	}
}

// Two live workers of one name share a roster row, which is the newer one's.
// The older one's turn must not take its mail or use up its watchers.
func TestEventFromAnotherLaunchIsIgnored(t *testing.T) {
	s, _ := newTestService(t, &fakeAdapter{})
	want := Worker{Name: "w1", Harness: HarnessClaude, Launch: "new", Socket: "/run/new.sock", State: StateBusy, Watchers: []string{"coord"}}
	if err := s.Roster.Put(want); err != nil {
		t.Fatal(err)
	}
	for _, launch := range []string{"old", ""} {
		_, err := s.ApplyEvent(context.Background(), Event{Worker: "w1", State: StateIdle, Launch: launch, Socket: "/run/old.sock"})
		if !errors.Is(err, ErrNotTurnEvent) {
			t.Fatalf("launch %q: err = %v, want ErrNotTurnEvent", launch, err)
		}
		if got, _ := s.Roster.Get("w1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("launch %q changed the row to %+v", launch, got)
		}
	}
	if got, err := s.ApplyEvent(context.Background(), Event{Worker: "w1", State: StateIdle, Launch: "new"}); err != nil || len(got) != 1 {
		t.Fatalf("its own event: notified %v, %v", got, err)
	}
}

// The notice someone waits on goes before an older, slow message, which uses up
// the event's budget.
func TestIdleNoticeGoesBeforeTheBacklog(t *testing.T) {
	ad := &slowAdapter{step: EventFlushBudget}
	s, clock := newTestService(t, ad)
	ad.clock = clock
	m := Message{V: 1, ID: newID(), From: "coord", To: "codex-1", Body: "old", Priority: PriorityNext, CreatedAt: clock.now()}
	if err := s.Box.Locked(func(tx *Tx) error { return tx.Enqueue(m, clock.now()) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Watch("pi-1", "coord"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyEvent(context.Background(), Event{Worker: "pi-1", State: StateIdle}); err != nil {
		t.Fatal(err)
	}
	if len(ad.texts) != 1 || !strings.Contains(ad.texts[0], "pi-1 finished its turn") {
		t.Fatalf("delivered %q, want the notice alone", ad.texts)
	}
}

// Mail that backed off while a claude worker started goes out when its turn
// stops: no later event may come to retry it.
func TestClaudeIdleSkipsItsBackoff(t *testing.T) {
	ad := &fakeAdapter{errs: []error{NotReady("starting")}}
	s, _ := newTestService(t, ad)
	if err := s.Roster.Put(Worker{Name: "w1", Harness: HarnessClaude}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if res, err := s.Send(ctx, "coord", "w1", "hi", PriorityNext); err != nil || res.Status != StatusQueued {
		t.Fatalf("send = %+v, %v", res, err)
	}
	if _, err := s.ApplyEvent(ctx, Event{Worker: "w1", State: StateIdle}); err != nil {
		t.Fatal(err)
	}
	if ad.calls != 2 {
		t.Fatalf("%d attempts, want the retry at the turn's end", ad.calls)
	}
}
