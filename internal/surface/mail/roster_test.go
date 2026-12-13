//go:build unix

package mail

import (
	"errors"
	"testing"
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
