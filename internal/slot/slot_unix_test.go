// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package slot

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// childDir makes a re-executed test binary hold a slot in the line there.
const childDir = "FORGECTL_SLOT_TEST_CHILD"

func TestMain(m *testing.M) {
	if base := os.Getenv(childDir); base != "" {
		h, err := New(base).Acquire(context.Background(), Request{Max: 1, Wait: time.Minute, Program: "child"})
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		fmt.Println(h.ID())
		time.Sleep(time.Minute) // the parent kills it
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func acquire(t *testing.T, l *Line, r Request) *Held {
	t.Helper()
	h, err := l.Acquire(t.Context(), r)
	if err != nil {
		t.Fatalf("Acquire(%+v): %v", r, err)
	}
	t.Cleanup(h.Release)
	return h
}

func status(t *testing.T, l *Line) Status {
	t.Helper()
	st, err := l.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// waitFor polls until ok, so no test depends on how fast a goroutine joins.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Mutation: make tryStart ignore len(st.Running) (the peak passes the limit).
func TestAcquire_NeverRunsMoreThanTheLimit(t *testing.T) {
	l := New(t.TempDir())
	const limit, callers = 3, 12
	var running, peak atomic.Int32
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			h, err := l.Acquire(t.Context(), Request{Max: limit, Wait: 30 * time.Second})
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			n := running.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(20 * time.Millisecond)
			running.Add(-1)
			h.Release()
		})
	}
	wg.Wait()
	if got := peak.Load(); got > limit {
		t.Errorf("%d callers ran at once, limit %d", got, limit)
	}
	if st := status(t, l); len(st.Running)+len(st.Waiting) != 0 {
		t.Errorf("tickets left behind: %+v", st)
	}
}

// Mutation: drop the len(st.Waiting) test in tryStart (a later caller with
// room under its own limit starts first).
func TestAcquire_ServesTheLineInOrder(t *testing.T) {
	l := New(t.TempDir())
	holder := acquire(t, l, Request{Max: 1})

	order := make(chan string, 2)
	var wg sync.WaitGroup
	join := func(name string, limit int) {
		seen := make(chan Status, 1)
		wg.Go(func() {
			h, err := l.Acquire(t.Context(), Request{Max: limit, Wait: 30 * time.Second, Program: name, OnWait: func(st Status) { seen <- st }})
			if err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			order <- name
			h.Release()
		})
		select {
		case <-seen:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s was not told it is waiting", name)
		}
	}
	join("first", 1)
	join("second", 5) // has room under its own limit, but first is ahead

	st := status(t, l)
	if len(st.Waiting) != 2 || st.Waiting[0].Program != "first" || st.Waiting[1].Program != "second" {
		t.Errorf("waiting = %+v, want first then second", st.Waiting)
	}
	select {
	case name := <-order:
		t.Fatalf("%s started while the slot was held", name)
	case <-time.After(3 * pollEvery):
	}
	holder.Release()
	wg.Wait()
	if a, b := <-order, <-order; a != "first" || b != "second" {
		t.Errorf("order = %s, %s", a, b)
	}
}

func TestAcquire_TimesOutAndLeavesTheLine(t *testing.T) {
	l := New(t.TempDir())
	acquire(t, l, Request{Max: 1})
	for _, wait := range []time.Duration{0, 50 * time.Millisecond} {
		if _, err := l.Acquire(t.Context(), Request{Max: 1, Wait: wait}); !errors.Is(err, ErrTimeout) {
			t.Errorf("wait %s: err = %v, want ErrTimeout", wait, err)
		}
	}
	if st := status(t, l); len(st.Running) != 1 || len(st.Waiting) != 0 {
		t.Errorf("status = %+v, want one running and none waiting", st)
	}
}

func TestAcquire_CancelLeavesTheLine(t *testing.T) {
	l := New(t.TempDir())
	acquire(t, l, Request{Max: 1})
	ctx, cancel := context.WithCancel(t.Context())
	_, err := l.Acquire(ctx, Request{Max: 1, Wait: time.Minute, OnWait: func(Status) { cancel() }})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if st := status(t, l); len(st.Waiting) != 0 {
		t.Errorf("a cancelled caller is still in the line: %+v", st.Waiting)
	}
}

// A process killed with SIGKILL runs no cleanup. Its slot, and its place in
// the line, must come free anyway. Mutation: make live count a ticket whose
// lock it could take.
func TestAcquire_KilledProcessesDoNotBlock(t *testing.T) {
	base := t.TempDir()
	l := New(base)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	start := func() (*exec.Cmd, *bufio.Reader) {
		cmd := exec.CommandContext(t.Context(), self) //nolint:gosec // G204: re-runs this test binary in helper mode
		cmd.Env = append(os.Environ(), childDir+"="+base)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, bufio.NewReader(out)
	}
	holder, out := start()
	line, err := out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	id := line[:len(line)-1]
	if held, err := l.Holds(t.Context(), id); err != nil || !held {
		t.Fatalf("Holds(%q) = %v, %v; want true", id, held, err)
	}
	waiter, _ := start()
	waitFor(t, "the second child to wait", func() bool { return len(status(t, l).Waiting) == 1 })

	// The waiter first, so it dies in the line and never gets the slot.
	for _, c := range []*exec.Cmd{waiter, holder} {
		if err := c.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = c.Wait()
	}
	if held, err := l.Holds(t.Context(), id); err != nil || held {
		t.Errorf("Holds after the kill = %v, %v; want false", held, err)
	}
	if st := status(t, l); len(st.Running)+len(st.Waiting) != 0 {
		t.Errorf("dead callers still count: %+v", st)
	}
	acquire(t, l, Request{Max: 1}).Release()
	left, err := filepath.Glob(filepath.Join(base, leafName, "*-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("dead tickets not removed: %v, %v", left, err)
	}
}

func TestStatus_NoLineYetWritesNothing(t *testing.T) {
	base := t.TempDir()
	if st := status(t, New(base)); len(st.Running)+len(st.Waiting) != 0 {
		t.Errorf("status = %+v", st)
	}
	if ents, err := os.ReadDir(base); err != nil || len(ents) != 0 {
		t.Errorf("Status created %v (%v)", ents, err)
	}
}

func TestHolds_RefusesOtherNames(t *testing.T) {
	l := New(t.TempDir())
	acquire(t, l, Request{Max: 1})
	for _, id := range []string{"", "line.lock", "../slots/line.lock", "wait-000000000001-1", "run-000000000001-0"} {
		if held, err := l.Holds(t.Context(), id); held || err != nil {
			t.Errorf("Holds(%q) = %v, %v; want false", id, held, err)
		}
	}
}

// A file that is not a ticket must not take a slot: nothing would ever free it.
func TestAcquire_IgnoresFilesThatAreNotTickets(t *testing.T) {
	base := t.TempDir()
	l := New(base)
	acquire(t, l, Request{Max: 1}).Release()
	dir := filepath.Join(base, leafName)
	if err := os.Mkdir(filepath.Join(dir, "run-000000000001-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "run-000000000002-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	acquire(t, l, Request{Max: 1})
}

// A live caller whose ticket was hardlinked (a snapshot) still counts.
// Mutation: open tickets with privdir.OpenFile and skip what it refuses.
func TestAcquire_CountsAHardlinkedTicket(t *testing.T) {
	base := t.TempDir()
	l := New(base)
	h := acquire(t, l, Request{Max: 1})
	if err := os.Link(filepath.Join(base, leafName, h.ID()), filepath.Join(base, "snapshot")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(t.Context(), Request{Max: 1}); !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want ErrTimeout: the holder was not counted", err)
	}
}

// A ticket that cannot be opened is a failure, not a free slot.
func TestAcquire_UnopenableTicketIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
	base := t.TempDir()
	l := New(base)
	h := acquire(t, l, Request{Max: 1})
	if err := os.Chmod(filepath.Join(base, leafName, h.ID()), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(t.Context(), Request{Max: 1}); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want an open failure", err)
	}
}

// A lock that cannot be opened is a failure: running without it would break
// the limit.
func TestLocked_FailsWithoutItsDirectory(t *testing.T) {
	never := func() error { t.Error("ran without the lock"); return nil }
	open := func(t *testing.T, path string) int {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		dir, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(dir) })
		return dir
	}
	t.Run("removed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), leafName)
		dir := open(t, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := locked(t.Context(), dir, never); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("err = %v, want os.ErrNotExist", err)
		}
	})
	t.Run("unwritable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores file modes")
		}
		path := filepath.Join(t.TempDir(), leafName)
		dir := open(t, path)
		if err := os.Chmod(path, 0o500); err != nil { //nolint:gosec // G302: a directory needs its execute bit
			t.Fatal(err)
		}
		if err := locked(t.Context(), dir, never); err == nil {
			t.Error("locked succeeded in an unwritable directory")
		}
	})
}

// A waiter suspended past its own wait cannot leave the line, so the others
// pass it. Mutation: drop the overdue test in tryStart.
func TestAcquire_PassesAWaiterPastItsDeadline(t *testing.T) {
	l := New(t.TempDir())
	acquire(t, l, Request{Max: 1})
	dir, err := unix.Open(filepath.Join(l.base, leafName), unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	stuck := &Held{dir: dir}
	t.Cleanup(stuck.Release)
	if err := stuck.create(ticketFile(false, 2, 1), ticketBody{Leaves: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(t.Context(), Request{Max: 5}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout behind a waiter still in time", err)
	}
	if err := stuck.write(ticketBody{Leaves: time.Now().Add(-2 * overdue)}); err != nil {
		t.Fatal(err)
	}
	acquire(t, l, Request{Max: 5})
}

func TestDefaultMax(t *testing.T) {
	if n := DefaultMax(); n < 1 {
		t.Errorf("DefaultMax() = %d", n)
	}
}
