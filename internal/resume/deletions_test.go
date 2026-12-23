package resume

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const deletionID = "eeeeeeee-0000-0000-0000-0000000001de"

// deletionFixture is one live session, pid 777, whose per-session task
// directory holds tasks 1 and 2, already snapshotted once.
func deletionFixture(t *testing.T) (f *fixture, taskDir string, now time.Time) {
	t.Helper()
	f = newFixture(t)
	pinPids(t, map[int]bool{777: true, 778: true})
	now = time.Now()
	f.process(777, now)
	taskDir = filepath.Join(f.Paths.tasksDir(), deletionID)
	f.task(taskDir, "1", "first")
	f.task(taskDir, "2", "second")
	wantTasks(t, f, now, "1", "2")
	return f, taskDir, now
}

// process registers pid as the claude running the session, started at.
func (f *fixture) process(pid int, started time.Time) {
	f.t.Helper()
	body, err := json.Marshal(RegistryEntry{
		Pid: pid, SessionID: deletionID, Cwd: "/work", StartedAt: started.UnixMilli(),
		UpdatedAt: started.UnixMilli(), Status: "idle",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join(f.Paths.registryDir(), itoa(pid)+".json"), string(body))
}

func (f *fixture) remove(path string) {
	f.t.Helper()
	if err := os.RemoveAll(path); err != nil {
		f.t.Fatal(err)
	}
}

// wantTasks snapshots at now and checks which task ids the store then holds.
func wantTasks(t *testing.T, f *fixture, now time.Time, want ...string) {
	t.Helper()
	if res := Snapshot(f.Paths, now); len(res.Errs) != 0 {
		t.Fatalf("Snapshot: %v", res.Errs)
	}
	rec, ok := Load(f.Paths.StoreDir, deletionID)
	if !ok {
		t.Fatal("no record")
	}
	var got []string
	for _, task := range rec.Tasks {
		got = append(got, task.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("store holds tasks %v, want %v", got, want)
	}
}

func noSettleWait(t *testing.T, during func()) {
	t.Helper()
	prev := settleWait
	settleWait = during
	t.Cleanup(func() { settleWait = prev })
}

// TestSnapshot_ForgetsATaskTheSessionDeleted pins forgectl#1704: a task the
// session deleted while it ran stays deleted after exit and resume.
func TestSnapshot_ForgetsATaskTheSessionDeleted(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.remove(filepath.Join(taskDir, "2.json"))
	wantTasks(t, f, now, "1")

	// Exit: Claude Code deletes what is left, and the process goes.
	f.remove(taskDir)
	f.remove(filepath.Join(f.Paths.registryDir(), "777.json"))
	res, err := RestoreFor(f.Paths, deletionID)
	if err != nil || res.Written != 1 {
		t.Fatalf("RestoreFor = %+v, %v; want task 1 alone", res, err)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "2.json")); !os.IsNotExist(err) {
		t.Errorf("the deleted task came back: %v", err)
	}
}

// TestSnapshot_KeepsTasksDuringExitCleanup: a snapshot can run, from another
// session's hook, while this one is deleting its files on the way out. The
// process is still alive then, so emptiness alone must not read as deletion.
func TestSnapshot_KeepsTasksDuringExitCleanup(t *testing.T) {
	t.Run("every file gone", func(t *testing.T) {
		f, taskDir, now := deletionFixture(t)
		f.remove(filepath.Join(taskDir, "1.json"))
		f.remove(filepath.Join(taskDir, "2.json"))
		wantTasks(t, f, now, "1", "2")
	})
	t.Run("directory gone", func(t *testing.T) {
		f, taskDir, now := deletionFixture(t)
		f.remove(taskDir)
		wantTasks(t, f, now, "1", "2")
		wantTasks(t, f, now.Add(time.Hour), "1", "2")
	})
	t.Run("caught halfway", func(t *testing.T) {
		f, taskDir, now := deletionFixture(t)
		noSettleWait(t, func() { f.remove(filepath.Join(taskDir, "1.json")) })
		f.remove(filepath.Join(taskDir, "2.json"))
		wantTasks(t, f, now, "1", "2")
	})
	t.Run("process exits during the check", func(t *testing.T) {
		f, taskDir, now := deletionFixture(t)
		f.remove(filepath.Join(taskDir, "2.json"))
		// After the wait, the pass probes the process twice to list it as
		// live, and once more before it drops a task. It is gone by then.
		noSettleWait(t, func() {
			probes := 0
			pidAlive = func(int) bool { probes++; return probes <= 2 }
		})
		// One session written: it was still listed as live, so the last probe
		// is what kept task 2.
		if res := Snapshot(f.Paths, now); res.Sessions != 1 || res.Tasks != 2 || len(res.Errs) != 0 {
			t.Fatalf("Snapshot = %+v, want one session written with both tasks", res)
		}
	})
}

// TestSnapshot_ForgetsAnEmptiedListOnceTheSessionOutlivesIt: an exiting
// process does not stay up for a minute after its cleanup, so a list still
// empty by then was emptied on purpose.
func TestSnapshot_ForgetsAnEmptiedListOnceTheSessionOutlivesIt(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.remove(filepath.Join(taskDir, "1.json"))
	f.remove(filepath.Join(taskDir, "2.json"))
	wantTasks(t, f, now, "1", "2")
	wantTasks(t, f, now.Add(emptyGrace/2), "1", "2")
	wantTasks(t, f, now.Add(emptyGrace))
}

// TestSnapshot_ForgetsClearedTasksWhenANewOneAppears: emptied, then a new
// task: the session is plainly still using the list.
func TestSnapshot_ForgetsClearedTasksWhenANewOneAppears(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.remove(filepath.Join(taskDir, "1.json"))
	f.remove(filepath.Join(taskDir, "2.json"))
	wantTasks(t, f, now, "1", "2")
	f.task(taskDir, "3", "third")
	wantTasks(t, f, now, "3")
}

// TestSnapshot_KeepsRescuedTasksAcrossAPlainResume: after exit cleanup, a
// `claude --resume` that did not go through forgectl starts with an empty
// list. The new process never saw tasks 1 and 2, so their absence says
// nothing, and the rescue must survive its first new task.
func TestSnapshot_KeepsRescuedTasksAcrossAPlainResume(t *testing.T) {
	for name, pid := range map[string]int{"new pid": 778, "reused pid": 777} {
		t.Run(name, func(t *testing.T) {
			f, taskDir, now := deletionFixture(t)
			f.remove(taskDir)
			f.remove(filepath.Join(f.Paths.registryDir(), "777.json"))
			f.process(pid, now.Add(time.Minute))
			f.task(taskDir, "3", "third")
			wantTasks(t, f, now, "1", "2", "3")
			wantTasks(t, f, now.Add(time.Hour), "1", "2", "3")
		})
	}
}

// TestSnapshot_ForgetsATaskDeletedInTheFirstTurnAfterRestore: forgectl put
// the tasks back and then became the claude process, so the first snapshot
// can already tell a deletion.
func TestSnapshot_ForgetsATaskDeletedInTheFirstTurnAfterRestore(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.remove(taskDir)
	f.remove(filepath.Join(f.Paths.registryDir(), "777.json"))
	if res, err := RestoreFor(f.Paths, deletionID); err != nil || res.Written != 2 {
		t.Fatalf("RestoreFor = %+v, %v", res, err)
	}
	pid := os.Getpid()
	pinPids(t, map[int]bool{pid: true})
	f.process(pid, now)
	f.remove(filepath.Join(taskDir, "2.json"))
	wantTasks(t, f, now, "1")
}

// TestSnapshot_KeepsATaskCaughtMidWrite: a file that is there but does not
// parse is being written, not deleted.
func TestSnapshot_KeepsATaskCaughtMidWrite(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.write(filepath.Join(taskDir, "2.json"), `{"id":"2","subj`)
	wantTasks(t, f, now, "1", "2")
}

// TestSnapshot_SettleWaitDoesNotOverwriteANewerRecord: while one hook waits,
// the session's own hook can store a newer record and the session can start to
// exit: its task files are gone while its process is still up.
func TestSnapshot_SettleWaitDoesNotOverwriteANewerRecord(t *testing.T) {
	f, taskDir, now := deletionFixture(t)
	f.remove(filepath.Join(taskDir, "2.json"))
	noSettleWait(t, func() {
		f.task(taskDir, "3", "third")
		settleWait = func() {}
		wantTasks(t, f, now, "1", "3")
		f.remove(taskDir)
	})
	if res := Snapshot(f.Paths, now); res.Sessions != 1 || len(res.Errs) != 0 {
		t.Fatalf("Snapshot = %+v, want the session written", res)
	}
	rec, _ := Load(f.Paths.StoreDir, deletionID)
	if len(rec.Tasks) != 2 || rec.Tasks[1].ID != "3" {
		t.Errorf("store holds %+v, want the newer record's tasks 1 and 3", rec.Tasks)
	}
}

// TestSnapshot_KeepsTasksWhenAnotherProcessHeldTheSession: one session open in
// two terminals. The first one's exit cleanup empties the directory both use.
func TestSnapshot_KeepsTasksWhenAnotherProcessHeldTheSession(t *testing.T) {
	for name, next := range map[string]string{"list stays empty": "", "new task first": "3"} {
		t.Run(name, func(t *testing.T) {
			f, taskDir, now := deletionFixture(t)
			f.process(778, now.Add(time.Second))
			wantTasks(t, f, now, "1", "2")
			f.remove(filepath.Join(taskDir, "1.json"))
			f.remove(filepath.Join(taskDir, "2.json"))
			f.remove(filepath.Join(f.Paths.registryDir(), "777.json"))
			want := []string{"1", "2"}
			if next != "" {
				f.task(taskDir, next, "third")
				want = append(want, next)
			}
			wantTasks(t, f, now, want...)
			wantTasks(t, f, now.Add(2*emptyGrace), want...)
			wantTasks(t, f, now.Add(4*emptyGrace), want...)
		})
	}
}

// TestSnapshot_KeepsTasksWhenTheRecordPointsAtATeamDirectory: a resumed
// session reads its own directory, so what happens in the team directory the
// record still names is not its doing.
func TestSnapshot_KeepsTasksWhenTheRecordPointsAtATeamDirectory(t *testing.T) {
	f := newFixture(t)
	pinPids(t, map[int]bool{777: true})
	now := time.Now()
	team := filepath.Join(f.Paths.tasksDir(), "session-12345678")
	f.task(team, "1", "first")
	f.task(team, "2", "second")
	if err := Save(f.Paths.StoreDir, &Record{ID: deletionID, Cwd: "/work", LastSeen: now, TaskDir: team, Tasks: ReadTaskDir(team)}); err != nil {
		t.Fatal(err)
	}
	if res, err := RestoreFor(f.Paths, deletionID); err != nil || res.Written != 2 {
		t.Fatalf("RestoreFor = %+v, %v", res, err)
	}
	f.process(777, now)
	wantTasks(t, f, now, "1", "2")
	f.remove(filepath.Join(team, "2.json"))
	wantTasks(t, f, now, "1", "2")
}
