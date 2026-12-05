//go:build unix

package desk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// deadPID returns the pid of a process that has already exited and been
// reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// noHang fails the test when fn has not returned within a few seconds.
func noHang(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked; a FIFO must be refused, not opened for a writer that never comes", what)
	}
}

func mkfifo(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReadersRefuseAFIFO plants a FIFO at every file the dashboard reads
// each second, and at the l pager's log. None of them may block.
func TestReadersRefuseAFIFO(t *testing.T) {
	d := openDesk(t)
	root := d.Path()
	// A running batch whose status.tsv is a FIFO.
	writeFile(t, filepath.Join(root, DirRunning, "01-batch.manifest"), "a -- true\n", 0o600)
	mkfifo(t, filepath.Join(root, DirDone, "01-batch.d", "status.tsv"))
	// A finished item whose log and record are FIFOs.
	mkfifo(t, filepath.Join(root, DirDone, "02-x.log"))
	writeFile(t, filepath.Join(root, DirDone, "03-y.log"), "EXIT=0\n", 0o600)
	mkfifo(t, filepath.Join(root, DirDone, "03-y.sh"))
	// A running item with a dead owner whose events file is a FIFO, so lost()
	// reaches hasRunEnd.
	writeFile(t, filepath.Join(root, DirRunning, "04-z.sh"), script, 0o600)
	if err := d.writeMeta(DirRunning, "04-z", Meta{SHA256: "x", PID: deadPID(t)}); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(root, DirDone, "04-z.events"))
	// A skipped item and a running record that are FIFOs.
	mkfifo(t, filepath.Join(root, DirSkipped, "05-s.sh"))
	mkfifo(t, filepath.Join(root, DirRunning, "06-r.sh"))

	noHang(t, "Scan", func() {
		if _, err := d.Scan(); err != nil {
			t.Errorf("Scan: %v", err)
		}
	})
	noHang(t, "BatchStatus", func() {
		if _, err := d.BatchStatus("01-batch"); err == nil {
			t.Error("BatchStatus read a FIFO")
		}
	})
	noHang(t, "LogTail", func() {
		if _, _, err := d.LogTail("02-x", 1024); err == nil {
			t.Error("LogTail read a FIFO")
		}
	})
	noHang(t, "Record", func() {
		if _, _, err := d.Record("03-y"); err == nil {
			t.Error("Record read a FIFO")
		}
	})
	noHang(t, "Watcher.Poll", func() { _, _, _ = mustWatcher(t, d, "04-z").Poll() })
}

func mustWatcher(t *testing.T, d *Desk, name string) *Watcher {
	t.Helper()
	w, err := d.NewWatcher(name, 0)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// Claim moves the item before its meta. In that window running/ holds an
// item with no meta; it is a claim in progress, never lost, however old the
// file is.
func TestClaimInProgressIsNeverLost(t *testing.T) {
	d := openDesk(t)
	p := filepath.Join(d.Path(), DirRunning, "01-hi.sh")
	writeFile(t, p, script, 0o600)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	d.now = func() time.Time { return time.Now().Add(ClaimGrace * 10) }
	if got := scan(t, d).Running[0].State; got != StateRunning {
		t.Fatalf("a claim in progress reads as %s, want running", got)
	}
	if err := d.Skip("01-hi", SkipLost); err == nil {
		t.Fatal("Skip moved a claim in progress")
	}
	if _, st, _ := mustWatcher(t, d, "01-hi").Poll(); st != WatchWaiting {
		t.Fatalf("watch state %s, want waiting", st)
	}
}

// Claim writes claimed_at into the meta before it moves the item, so the
// meta that follows the item into running/ already carries it.
func TestClaimStampsClaimedAtBeforeTheMove(t *testing.T) {
	d := openDesk(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	d.now = func() time.Time { return at }
	name := claimOne(t, d)
	meta, ok, err := d.readMeta(DirRunning, name)
	if err != nil || !ok || meta.ClaimedAt == nil || !meta.ClaimedAt.Equal(at) {
		t.Fatalf("running meta = %+v ok=%v err=%v, want claimed_at %s", meta, ok, err, at)
	}
}

// An owner that holds the lock is alive, whatever the pid in meta says and
// however long it has run. Once the lock is gone (the owner died), the run is
// lost and Skip moves it, always as SkipLost.
func TestLiveOwnerPastTheGraceCannotBeSkipped(t *testing.T) {
	d := openDesk(t)
	name := claimOne(t, d)
	run, err := d.BeginRun(name, deadPID(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = run.Events.Close() })
	d.now = func() time.Time { return time.Now().Add(ClaimGrace * 10) }

	if got := scan(t, d).Running[0].State; got != StateRunning {
		t.Fatalf("with its lock held the run reads as %s, want running", got)
	}
	if err := d.Skip(name, SkipOperator); err == nil || !strings.Contains(err.Error(), "holds the lock") {
		t.Fatalf("Skip of a live owner = %v, want a refusal", err)
	}
	if err := d.Release(name, SkipLaunchFailed); err == nil {
		t.Fatal("Release of a live owner succeeded")
	}
	if _, st, _ := mustWatcher(t, d, name).Poll(); st != WatchRunning {
		t.Fatalf("watch state %s, want running", st)
	}

	run.lock.release(false) // the owner dies: the kernel drops its flock
	run.lock = nil
	if got := scan(t, d).Running[0].State; got != StateLost {
		t.Fatalf("after the owner died the run reads as %s, want lost", got)
	}
	if err := d.Skip(name, SkipOperator); err != nil {
		t.Fatalf("Skip of a lost run: %v", err)
	}
	if got := skipReason(t, d, name); got != SkipLost {
		t.Fatalf("a run skipped from running/ recorded %q, want %q", got, SkipLost)
	}
	if err := d.Unskip(name); err == nil {
		t.Fatal("a lost run was re-armed")
	}
}

// When BeginRun fails after writing its pid, the pid comes back out and the
// lock is dropped, so the claim can still be released.
func TestBeginRunFailureLeavesNoOwner(t *testing.T) {
	d := openDesk(t)
	name := claimOne(t, d)
	// Fail the step after the pid is written (opening the events file).
	saved := beforeRunStart
	t.Cleanup(func() { beforeRunStart = saved })
	written := false
	beforeRunStart = func(n string) error {
		meta, _, _ := d.readMeta(DirRunning, n)
		written = meta.PID == os.Getpid()
		return errors.New("events unavailable")
	}
	if _, err := d.BeginRun(name, os.Getpid()); err == nil {
		t.Fatal("BeginRun succeeded with no events file")
	}
	if !written {
		t.Fatal("the failure came before the pid was written; the test does not reach the undo")
	}
	meta, _, err := d.readMeta(DirRunning, name)
	if err != nil || meta.PID != 0 {
		t.Fatalf("after a failed BeginRun meta pid = %d (err %v), want 0", meta.PID, err)
	}
	if d.ownerAlive(name) {
		t.Fatal("a failed BeginRun left its lock held")
	}
	if err := d.Release(name, SkipLaunchFailed); err != nil {
		t.Fatalf("Release after a failed BeginRun: %v", err)
	}
}

// Launch refuses a TTY item (it runs in the desk's foreground) and ends the
// claim, rather than leave it ownerless until the grace runs out.
func TestLaunchReleasesARefusedTTYItem(t *testing.T) {
	d := openDesk(t)
	dropPending(t, d, "01-tty.sh", "#!/bin/bash\n# WHAT: x\n# WHY: y\n# TTY: yes\necho hi\n")
	scan(t, d)
	c, err := d.Claim("01-tty", queuedSHA(t, d, "01-tty"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Launch(c); err == nil {
		t.Fatal("Launch ran a TTY item detached")
	}
	if got := skipReason(t, d, "01-tty"); got != SkipLaunchFailed {
		t.Fatalf("skip reason %q, want %q", got, SkipLaunchFailed)
	}
}

// lostClaim claims an item that never gets an owner and moves the clock past
// the grace, so it is lost and Skip may move it.
func lostClaim(t *testing.T, d *Desk) string {
	t.Helper()
	name := claimOne(t, d)
	d.now = func() time.Time { return time.Now().Add(ClaimGrace * 10) }
	return name
}

// holdLock holds name's owner lock shared, as ownerAlive's probe does, from
// another open file. It returns once the lock is held, with a func that lets
// it go; cleanup lets it go too.
func holdLock(t *testing.T, d *Desk, name string) (letGo func()) {
	t.Helper()
	f, err := d.openLock(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return func() { _ = f.Close() }
}

// letGoAfterFirstTry holds name's lock through the first try of the settled
// retry and lets it go in the pause after it, so the retry finds it held once
// and free on the next try, whatever the host's timing.
func letGoAfterFirstTry(t *testing.T, d *Desk, name string) (pauses *int) {
	t.Helper()
	letGo := holdLock(t, d, name)
	pauses = new(int)
	saved := ownerLockPause
	t.Cleanup(func() { ownerLockPause = saved })
	ownerLockPause = func() {
		*pauses++
		letGo()
	}
	return pauses
}

// A probe holding the lock for a moment does not make Skip refuse: Skip
// retries over a short window and goes ahead once the probe lets go.
func TestSkipWaitsOutABriefProbe(t *testing.T) {
	d := openDesk(t)
	name := lostClaim(t, d)
	pauses := letGoAfterFirstTry(t, d, name)
	if err := d.Skip(name, SkipLost); err != nil {
		t.Fatalf("Skip refused behind a brief probe: %v", err)
	}
	if *pauses == 0 {
		t.Fatal("Skip never found the lock held; the test does not reach the retry")
	}
	if got := skipReason(t, d, name); got != SkipLost {
		t.Fatalf("skip reason %q, want %q", got, SkipLost)
	}
}

func TestReleaseWaitsOutABriefProbe(t *testing.T) {
	d := openDesk(t)
	name := claimOne(t, d)
	pauses := letGoAfterFirstTry(t, d, name)
	if err := d.Release(name, SkipLaunchFailed); err != nil {
		t.Fatalf("Release refused behind a brief probe: %v", err)
	}
	if *pauses == 0 {
		t.Fatal("Release never found the lock held; the test does not reach the retry")
	}
}

// A lock held for the whole retry window is a live owner: Skip and Release
// still refuse. The lock is held until both have answered: a timed hold
// could run out between Skip's window and Release's on a loaded host, and
// Release would then rightly find the lock free (forgectl#1083).
func TestALockHeldThroughoutStillRefuses(t *testing.T) {
	d := openDesk(t)
	name := lostClaim(t, d)
	letGo := holdLock(t, d, name)
	defer letGo()
	if err := d.Skip(name, SkipLost); err == nil || !strings.Contains(err.Error(), "holds the lock") {
		t.Fatalf("Skip behind a held lock = %v, want a refusal", err)
	}
	if err := d.Release(name, SkipLaunchFailed); err == nil || !strings.Contains(err.Error(), "lock is held") {
		t.Fatalf("Release behind a held lock = %v, want a refusal", err)
	}
}

// When the meta cannot follow the item into running/, Claim fails and the
// item ends in skipped/ (launch-failed) with its hash, not in running/ for
// ever as a claim in progress; no orphaned meta is left in pending/.
func TestClaimMetaFailureReleasesTheItem(t *testing.T) {
	d := openDesk(t)
	dropPending(t, d, "01-hi.sh", script)
	scan(t, d)
	saved := claimMeta
	t.Cleanup(func() { claimMeta = saved })
	claimMeta = func(*Desk, string) error { return errors.New("meta rename failed") }
	if _, err := d.Claim("01-hi", queuedSHA(t, d, "01-hi")); err == nil {
		t.Fatal("Claim succeeded with its meta left behind")
	}
	snap := scan(t, d)
	if len(snap.Running) != 0 || len(snap.Pending) != 0 {
		t.Fatalf("running %d, pending %d; want the item in skipped/ only", len(snap.Running), len(snap.Pending))
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != SkipLaunchFailed || snap.Skipped[0].Meta.SHA256 == "" {
		t.Fatalf("skipped = %+v, want one launch-failed item with its hash", snap.Skipped)
	}
	if _, err := os.Lstat(filepath.Join(d.Path(), DirPending, "01-hi"+extMeta)); err == nil {
		t.Error("the pending meta was left behind")
	}
}

// An I/O failure after the item and its meta reached running/ (here, the
// record stage) releases the item to skipped/ (launch-failed) at once,
// instead of leaving it claimed with no owner until the grace makes it lost.
func TestClaimStageFailureReleasesTheItem(t *testing.T) {
	d := openDesk(t)
	dropPending(t, d, "01-hi.sh", script)
	scan(t, d)
	saved := stageClaimRecord
	t.Cleanup(func() { stageClaimRecord = saved })
	stageClaimRecord = func(*Desk, string, string, []byte) error { return errors.New("record stage failed") }
	_, err := d.Claim("01-hi", queuedSHA(t, d, "01-hi"))
	if err == nil || !strings.Contains(err.Error(), "record stage failed") {
		t.Fatalf("Claim = %v, want the stage failure", err)
	}
	snap := scan(t, d)
	if len(snap.Running) != 0 || len(snap.Pending) != 0 {
		t.Fatalf("running %d, pending %d; want the item in skipped/ only", len(snap.Running), len(snap.Pending))
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != SkipLaunchFailed || snap.Skipped[0].Meta.SHA256 == "" {
		t.Fatalf("skipped = %+v, want one launch-failed item with its hash", snap.Skipped)
	}
}

// A read of the claimed bytes that fails after the move into running/
// releases the item to skipped/ (launch-failed) at once.
func TestClaimReadFailureReleasesTheItem(t *testing.T) {
	d := openDesk(t)
	dropPending(t, d, "01-hi.sh", script)
	scan(t, d)
	saved := readClaimed
	t.Cleanup(func() { readClaimed = saved })
	readClaimed = func(*Desk, string) ([]byte, error) { return nil, errors.New("claimed read failed") }
	_, err := d.Claim("01-hi", queuedSHA(t, d, "01-hi"))
	if err == nil || !strings.Contains(err.Error(), "claimed read failed") {
		t.Fatalf("Claim = %v, want the read failure", err)
	}
	wantOnlySkipped(t, d, SkipLaunchFailed)
}

// Bytes that changed after the move into running/, whose own move to
// skipped/ then fails, are released with reason changed, never launch-failed:
// the record must still say the bytes changed after approval.
func TestClaimChangedSkipFailureReleasesAsChanged(t *testing.T) {
	d := openDesk(t)
	dropPending(t, d, "01-hi.sh", script)
	scan(t, d)
	savedRead, savedSkip := readClaimed, skipClaimedChanged
	t.Cleanup(func() { readClaimed, skipClaimedChanged = savedRead, savedSkip })
	readClaimed = func(*Desk, string) ([]byte, error) { return []byte("echo swapped\n"), nil }
	skipClaimedChanged = func(*Desk, string, Kind, Meta, string) error { return errors.New("changed skip failed") }
	_, err := d.Claim("01-hi", queuedSHA(t, d, "01-hi"))
	if err == nil || !strings.Contains(err.Error(), "changed skip failed") {
		t.Fatalf("Claim = %v, want the skip failure", err)
	}
	wantOnlySkipped(t, d, SkipChanged)
}

// wantOnlySkipped asserts the desk holds one item, in skipped/ with reason
// and its hash, and nothing in pending/ or running/.
func wantOnlySkipped(t *testing.T, d *Desk, reason string) {
	t.Helper()
	snap := scan(t, d)
	if len(snap.Running) != 0 || len(snap.Pending) != 0 {
		t.Fatalf("running %d, pending %d; want the item in skipped/ only", len(snap.Running), len(snap.Pending))
	}
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != reason || snap.Skipped[0].Meta.SHA256 == "" {
		t.Fatalf("skipped = %+v, want one %s item with its hash", snap.Skipped, reason)
	}
}

// P1 from the re-review: a holder unlinks the lock file while BeginRun waits
// on it. BeginRun must not end up holding a lock on a nameless inode; it
// retakes the lock on the file the path names, so the run stays visible as a
// live owner.
func TestBeginRunRetakesALockUnlinkedWhileItWaited(t *testing.T) {
	d := openDesk(t)
	name := claimOne(t, d)
	l, held, err := d.tryLockOwner(name)
	if err != nil || held {
		t.Fatalf("tryLockOwner: held=%v err=%v", held, err)
	}
	got := make(chan *Run, 1)
	go func() {
		run, err := d.BeginRun(name, os.Getpid())
		if err != nil {
			t.Errorf("BeginRun: %v", err)
		}
		got <- run
	}()
	time.Sleep(100 * time.Millisecond) // BeginRun is now blocked on the lock
	l.release(true)                    // unlink while it waits
	run := <-got
	if run == nil {
		t.FailNow()
	}
	t.Cleanup(func() { _ = run.Finish(0, "ok") })
	if !d.ownerAlive(name) {
		t.Fatal("the live run's lock is invisible: it locked an unlinked file")
	}
	if _, held, _ := d.tryLockOwner(name); !held {
		t.Fatal("a second taker got the lock while the run was live")
	}
	d.now = func() time.Time { return time.Now().Add(ClaimGrace * 10) }
	if err := d.Skip(name, SkipLost); err == nil {
		t.Fatal("Skip moved a live run")
	}
}

// A Skip that refuses leaves the lock file where it is: removing it would
// strand a BeginRun waiting on that file (P1).
func TestARefusedSkipKeepsTheLockFile(t *testing.T) {
	d := openDesk(t)
	name := claimOne(t, d) // inside the grace: Skip refuses
	f, err := d.openLock(name)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := f.Stat()
	_ = f.Close()
	if err := d.Skip(name, SkipLost); err == nil {
		t.Fatal("Skip moved a claim inside the grace")
	}
	after, err := d.root.Lstat(lockName(name))
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("a refused Skip removed or replaced the lock file (err %v)", err)
	}
}

// R3: a Claim that died between its two renames leaves the item in running/
// with its meta, and that meta's claimed_at, still in pending/. Past the
// grace it is lost; Skip moves it with that meta and clears pending/.
func TestClaimDiedBetweenRenamesIsLostAfterTheGrace(t *testing.T) {
	d := openDesk(t)
	start := time.Now()
	d.now = func() time.Time { return start }
	saved := claimMeta
	t.Cleanup(func() { claimMeta = saved })
	claimMeta = func(*Desk, string) error { return nil } // the claimant dies before moving the meta
	name := claimOne(t, d)
	if _, err := os.Lstat(filepath.Join(d.Path(), DirPending, name+extMeta)); err != nil {
		t.Fatalf("the fixture needs the meta left in pending/: %v", err)
	}

	d.now = func() time.Time { return start.Add(ClaimGrace - time.Second) }
	if got := scan(t, d).Running[0].State; got != StateRunning {
		t.Fatalf("inside the grace: %s, want running", got)
	}
	d.now = func() time.Time { return start.Add(ClaimGrace + time.Second) }
	if got := scan(t, d).Running[0].State; got != StateLost {
		t.Fatalf("past the grace: %s, want lost", got)
	}
	if err := d.Skip(name, SkipLost); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	snap := scan(t, d)
	if len(snap.Skipped) != 1 || snap.Skipped[0].Meta.SkipReason != SkipLost || snap.Skipped[0].Meta.SHA256 == "" {
		t.Fatalf("skipped = %+v, want the item with its carried meta, as lost", snap.Skipped)
	}
	if _, err := os.Lstat(filepath.Join(d.Path(), DirPending, name+extMeta)); err == nil {
		t.Fatal("the stale pending meta was left behind")
	}
}

// R5: a log that appears at done/<name>.log after BeginRun's check (another
// run's) ends this run in skipped/ as name-reused. The other run's log and
// record are untouched, and the item cannot be re-armed.
func TestSuperviseLeavesAnotherRunsLogAlone(t *testing.T) {
	for _, tc := range []struct{ file, body string }{
		{"01-hi.sh", script},
		{"01-hi.manifest", "# WHAT: x\n# WHY: y\na -- true\n"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			d := openDesk(t)
			dropPending(t, d, tc.file, tc.body)
			scan(t, d)
			sha := queuedSHA(t, d, "01-hi")
			c, err := d.Claim("01-hi", sha)
			if err != nil {
				t.Fatal(err)
			}
			logPath := filepath.Join(d.Path(), DirDone, "01-hi.log")
			recordPath := filepath.Join(d.Path(), DirDone, tc.file)
			saved := beforeRunStart
			t.Cleanup(func() { beforeRunStart = saved })
			beforeRunStart = func(string) error {
				writeFile(t, logPath, "other run\n", 0o600)
				writeFile(t, recordPath, "other record\n", 0o600)
				return nil
			}
			if rc, err := d.supervise("01-hi", sha, c.Kind); err == nil || rc != 2 {
				t.Fatalf("supervise = %d, %v; want 2 and an error", rc, err)
			}
			for p, want := range map[string]string{logPath: "other run\n", recordPath: "other record\n"} {
				if data, _ := os.ReadFile(p); string(data) != want { //nolint:gosec // G304: a path under t.TempDir
					t.Errorf("%s = %q, want it untouched (%q)", filepath.Base(p), data, want)
				}
			}
			if got := skipReason(t, d, "01-hi"); got != SkipReused {
				t.Fatalf("skip reason %q, want %q", got, SkipReused)
			}
			if err := d.Unskip("01-hi"); err == nil {
				t.Fatal("a name-reused item was re-armed")
			}
		})
	}
}
