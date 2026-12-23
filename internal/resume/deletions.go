package resume

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Claude Code deletes a task's file both when the session deletes the task and,
// for every task, when the session exits. The store must follow the first and
// ignore the second (#1704). A file's absence cannot tell them apart, so the
// record also keeps what the running process was last seen to have:
//
//   - only a task THIS process had can have been deleted by it. After an exit
//     cleanup, a `claude --resume` starts without the old tasks, and that
//     absence means nothing;
//   - a list with some tasks left is in use, so the missing ones were deleted;
//   - an empty list is ambiguous. It counts as deleted only once the process
//     has outlived it by emptyGrace, which an exiting process does not.
//
// Every doubt keeps the task: bringing back a deleted task costs a second
// deletion, and dropping a live one loses it.

// emptyGrace is how long a session must keep running with an emptied task list
// before its tasks count as deleted rather than cleaned up at exit.
const emptyGrace = time.Minute

// settleWait pauses before a partly emptied list is read again, so a snapshot
// that lands in the middle of an exit cleanup sees it finish. It runs only
// when a task has just gone missing. A seam so tests can act during the pause.
var settleWait = func() { time.Sleep(200 * time.Millisecond) }

// taskState is what one snapshot concludes about a session's tasks: the
// fields of the same names on Record.
type taskState struct {
	Tasks      []Task
	SeenTasks  []string
	EmptySince time.Time
}

// reconcileTasks folds the task directory's current contents into the prior
// record, dropping the tasks the running process deleted. prior may be nil.
func reconcileTasks(p Paths, e RegistryEntry, prior *Record, dir string, now time.Time) taskState {
	// Names before bodies: a task deleted between the two reads is then one
	// this process had, so the next snapshot can drop it.
	present, err := taskIDsIn(dir)
	live := ReadTaskDir(dir)
	if prior == nil {
		return taskState{Tasks: live, SeenTasks: present}
	}
	keep := taskState{Tasks: mergeTasks(prior.Tasks, live), SeenTasks: prior.SeenTasks, EmptySince: prior.EmptySince}
	if !sameProcess(prior.Proc, e) {
		return taskState{Tasks: keep.Tasks, SeenTasks: present}
	}
	if dir == "" || err != nil {
		return keep
	}
	if dir != prior.TaskDir {
		return taskState{Tasks: keep.Tasks, SeenTasks: present}
	}

	gone := missingFrom(prior.SeenTasks, present)
	if len(gone) == 0 {
		return taskState{Tasks: keep.Tasks, SeenTasks: present}
	}
	if len(present) > 0 {
		settleWait()
		if present, err = taskIDsIn(dir); err != nil {
			return keep
		}
		gone = missingFrom(prior.SeenTasks, present)
	}
	if len(present) == 0 {
		if keep.EmptySince.IsZero() {
			keep.EmptySince = now
		}
		if now.Sub(keep.EmptySince) < emptyGrace {
			return keep
		}
	}
	if !stillRunning(p, e) {
		return keep
	}
	tasks := slices.DeleteFunc(keep.Tasks, func(t Task) bool { return slices.Contains(gone, t.ID) })
	return taskState{Tasks: tasks, SeenTasks: present}
}

// taskIDsIn lists the task ids that have a file in dir, whether or not the
// file parses: one caught mid-write is still there. A missing dir is an error.
func taskIDsIn(dir string) ([]string, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && !e.IsDir() && validTaskID(id) {
			ids = append(ids, id)
		}
	}
	sortTaskIDs(ids)
	return ids, nil
}

// missingFrom returns the ids of had that has lacks.
func missingFrom(had, has []string) []string {
	var out []string
	for _, id := range had {
		if !slices.Contains(has, id) {
			out = append(out, id)
		}
	}
	return out
}

// procKey names one claude process. A pid alone can be reused, so an entry
// with no start time has no key and its deletions are never judged.
func procKey(e RegistryEntry) string {
	if e.StartedAt == 0 && e.ProcStart == "" {
		return ""
	}
	return strconv.Itoa(e.Pid) + "/" + strconv.FormatInt(e.StartedAt, 10) + "/" + e.ProcStart
}

// restoredProcKey marks a record whose tasks this forgectl process has just
// put back. `forgectl resume` then execs claude, which keeps the pid.
func restoredProcKey(pid int) string { return "restored/" + strconv.Itoa(pid) }

func sameProcess(proc string, e RegistryEntry) bool {
	key := procKey(e)
	return key != "" && (proc == key || proc == restoredProcKey(e.Pid))
}

// stillRunning re-reads e's registry file and reports whether the same process
// still holds the session.
func stillRunning(p Paths, e RegistryEntry) bool {
	fresh, ok := ReadEntry(p, e.Pid)
	return ok && fresh.Live && fresh.SessionID == e.SessionID && procKey(fresh) == procKey(e)
}

// markRestored records that the tasks now in target are ones the claude
// process about to replace this one will have, so its first snapshot can tell
// a deletion. Best effort: without it, a task deleted before that snapshot
// comes back once.
func markRestored(p Paths, rec *Record, target string) {
	if rec.TaskDir != target && isDir(rec.TaskDir) {
		// The next snapshot will read that directory, not target.
		return
	}
	ids, err := taskIDsIn(target)
	if err == nil {
		rec.TaskDir, rec.Proc, rec.SeenTasks, rec.EmptySince = target, restoredProcKey(os.Getpid()), ids, time.Time{}
		err = Save(p.StoreDir, rec)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Failed to record restored tasks.", "session", rec.ID, "error", termsafe.Error(err))
	}
}
