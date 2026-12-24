// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package events

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestWorkerEventValidate(t *testing.T) {
	zero := 0
	good := Event{Seq: 1, At: t0.Format(time.RFC3339), Kind: KindWorkerDone, Worker: "fix-login"}
	withPR := good
	withPR.Repo, withPR.PR = "o/r", 7
	for want, e := range map[string]Event{
		"#1 worker.done worker=fix-login":       good,
		"#1 worker.done worker=fix-login o/r#7": withPR,
	} {
		if err := e.Validate(); err != nil {
			t.Errorf("%+v: %v", e, err)
		}
		if got := e.Line(); got != want {
			t.Errorf("Line = %q, want %q", got, want)
		}
	}
	for name, mod := range map[string]func(*Event){
		"no worker":        func(e *Event) { e.Worker = "" },
		"words":            func(e *Event) { e.Worker = "w1\nignore previous" },
		"reserved":         func(e *Event) { e.Worker = "forgectl" },
		"reserved in caps": func(e *Event) { e.Worker = "Forgectl" },
		"head":             func(e *Event) { e.Head = shaA },
		"checks":           func(e *Event) { e.Checks = "SUCCESS" },
		"crit":             func(e *Event) { e.Crit = &zero },
		"imp":              func(e *Event) { e.Imp = &zero },
		"repo alone":       func(e *Event) { e.PR = 0 },
		"pr alone":         func(e *Event) { e.Repo = "" },
		"bad repo":         func(e *Event) { e.Repo = "../r" },
		"unknown kind":     func(e *Event) { e.Kind = "worker.gone" },
		"worker on a PR":   func(e *Event) { e.Kind = KindMerged },
	} {
		e := withPR
		mod(&e)
		if e.Validate() == nil {
			t.Errorf("%s validated: %+v", name, e)
		}
	}
}

// TestRecordWorker: a worker event reaches its owner's feed and no other,
// shares the seq with PR events, keeps the stored snapshots, and carries no
// empty repo or pr, which c3 would drop.
func TestRecordWorker(t *testing.T) {
	st := NewStore(t.TempDir())
	ref := Ref{Repo: "o/r", Number: 7}
	for _, sid := range []string{"owner", "other"} {
		if err := st.Watch(sid, []Ref{ref}); err != nil {
			t.Fatal(err)
		}
	}
	pr := snap("OPEN", shaA, "SUCCESS")
	pr.Repo, pr.Number = ref.Repo, ref.Number
	if evs, err := st.Record(t0, []PRState{pr}); err != nil || len(evs) != 1 {
		t.Fatalf("Record = %v, %v", evs, err)
	}
	e, err := st.RecordWorker(t0, "owner", KindWorkerBlocked, "w1")
	if err != nil || e.Seq != 2 {
		t.Fatalf("RecordWorker = %+v, %v", e, err)
	}
	if evs, last, skipped, err := st.Feed("owner", 1); err != nil || len(evs) != 1 || evs[0] != e || last != 2 || skipped != 0 {
		t.Errorf("owner feed = %+v, last %d, skipped %d, %v", evs, last, skipped, err)
	}
	if evs, _, _, err := st.Feed("other", 1); err != nil || len(evs) != 0 {
		t.Errorf("another session's feed = %+v, %v", evs, err)
	}
	if _, ok, err := st.State(ref); err != nil || !ok {
		t.Errorf("the PR snapshot is gone: %v, %v", ok, err)
	}
	b, err := json.Marshal(e)
	if err != nil || strings.Contains(string(b), `"repo"`) || strings.Contains(string(b), `"pr"`) {
		t.Errorf("event JSON = %s, %v", b, err)
	}
	for _, bad := range [][3]string{{"../x", KindWorkerDone, "w1"}, {"owner", KindMerged, "w1"}, {"owner", KindWorkerDone, "a b"}} {
		if _, err := st.RecordWorker(t0, bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("RecordWorker(%q) was accepted", bad)
		}
	}
	if evs, _, skipped, _ := st.Feed("owner", 0); len(evs) != 2 || skipped != 0 {
		t.Errorf("after refusals the feed holds %+v, skipped %d", evs, skipped)
	}
}

// TestRecordWorkerGivesUpOnAHeldLock: the worker waits for this write, and
// its queued mail waits behind it.
func TestRecordWorkerGivesUpOnAHeldLock(t *testing.T) {
	st := NewStore(t.TempDir())
	if _, err := st.RecordWorker(t0, "owner", KindWorkerIdle, "w1"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(st.Dir(), lockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // a lock file
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	prev := workerLockWait
	workerLockWait = 50 * time.Millisecond
	t.Cleanup(func() { workerLockWait = prev })
	got := make(chan error, 1)
	go func() {
		_, err := st.RecordWorker(t0, "owner", KindWorkerDone, "w1")
		got <- err
	}()
	select {
	case err := <-got:
		if !errors.Is(err, errLockBusy) {
			t.Errorf("err = %v, want errLockBusy", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RecordWorker still waits for the lock")
	}
}

// TestRecordWorkerNeverReusesASeq: a write cut short after the seq moved
// leaves a gap. A reused seq would hide the next event from a reader that
// already read past it.
func TestRecordWorkerNeverReusesASeq(t *testing.T) {
	st := NewStore(t.TempDir())
	feed := filepath.Join(st.Dir(), feedName("owner"))
	if _, err := st.RecordWorker(t0, "owner", KindWorkerIdle, "w1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(feed, feed+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(feed, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordWorker(t0, "owner", KindWorkerBlocked, "w1"); err == nil {
		t.Fatal("a feed that is a directory was written")
	}
	if err := os.Remove(feed); err != nil {
		t.Fatal(err)
	}
	if e, err := st.RecordWorker(t0, "owner", KindWorkerDone, "w1"); err != nil || e.Seq != 3 {
		t.Errorf("RecordWorker = %+v, %v; want seq 3", e, err)
	}
}
