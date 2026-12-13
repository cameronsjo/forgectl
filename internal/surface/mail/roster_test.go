//go:build unix

package mail

import (
	"errors"
	"testing"
	"time"
)

func TestRosterRegister(t *testing.T) {
	r := FileRoster{Dir: t.TempDir()}
	coord := Worker{Name: CoordinatorName, Harness: HarnessClaude, Coordinator: true, Socket: "/tmp/c.sock"}
	if err := r.Register(coord, Worker{Name: "w1", Harness: HarnessCodex, Worktree: "/a"}); err != nil {
		t.Fatal(err)
	}
	// A worker watches the coordinator, and w1 learns its codex thread.
	for name, fn := range map[string]func(*Worker) error{
		CoordinatorName: func(w *Worker) error { w.Watchers = []string{"w1"}; return nil },
		"w1":            func(w *Worker) error { w.ThreadID = "old"; return nil },
	} {
		if err := r.Update(name, fn); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Register(coord, Worker{Name: "w2", Harness: HarnessPi}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(coord, Worker{Name: "w1", Harness: HarnessClaude, Worktree: "/b"}); err != nil {
		t.Fatal(err)
	}

	all, err := r.List()
	if err != nil || len(all) != 3 {
		t.Fatalf("roster = %+v, %v; want three entries", all, err)
	}
	if c, err := r.Get(CoordinatorName); err != nil || len(c.Watchers) != 1 {
		t.Fatalf("coordinator = %+v, %v; a later launch dropped its watcher", c, err)
	}
	if w, err := r.Get("w1"); err != nil || w.ThreadID != "" || w.Worktree != "/b" {
		t.Fatalf("relaunched w1 = %+v, %v; want a fresh entry", w, err)
	}
	if err := r.Register(coord, Worker{Name: CoordinatorName}); !errors.Is(err, ErrBadName) {
		t.Fatalf("a worker took the coordinator's name: %v", err)
	}
}

// TestRegisterLaunchFailsOldMail: mail queued for a worker does not reach a
// later worker launched under its name, and other workers' mail stays queued.
func TestRegisterLaunchFailsOldMail(t *testing.T) {
	notReady := NotReady("not started")
	s, c := newTestService(t, &fakeAdapter{errs: []error{notReady, notReady}})
	for _, to := range []string{"pi-1", "codex-1"} {
		if res, err := s.Send(t.Context(), "coord", to, "for "+to, ""); err != nil || res.Status != StatusQueued {
			t.Fatalf("send to %s = %+v, %v; want queued", to, res, err)
		}
	}
	coord := Worker{Name: "coord", Harness: HarnessClaude, Coordinator: true}
	if err := RegisterLaunch(s.Box.Dir, coord, Worker{Name: "pi-1", Harness: HarnessPi}, c.now()); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	if rep, err := s.Flush(t.Context()); err != nil || rep.Sent != 1 {
		t.Fatalf("flush = %+v, %v; want only codex-1's mail sent", rep, err)
	}
	entries, err := s.Messages(nil)
	if err != nil || len(entries) != 2 {
		t.Fatalf("messages = %+v, %v", entries, err)
	}
	for i, want := range []Status{StatusFailed, StatusSent} {
		if entries[i].Status != want {
			t.Errorf("message to %s is %s, want %s", entries[i].Msg.To, entries[i].Status, want)
		}
	}
}
