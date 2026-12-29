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

// Claude Code deletes a task's file when the session deletes the task, and can
// delete every task's file when the session exits (2.1.357 was seen to leave
// them). The store must follow the first and
// ignore the second (#1704). A file's absence cannot tell them apart, so the
// record also keeps what the running process was last seen to have:
//
//   - only a task THIS process had can have been deleted by it. After an exit
//     cleanup, a `claude --resume` starts without the old tasks, and that
//     absence means nothing;
//   - a list with some tasks left is in use, so the missing ones were deleted;
//   - an empty list is ambiguous. It counts as deleted only once a snapshot
//     finds the process still running emptyGrace after one first saw the list
//     empty, which an exiting process is not;
//   - with two processes on one session, one's exit cleanup empties the list of
//     the other, so nothing is judged while both run or from what was seen then;
//   - a session with its own task directory reads that one, so changes in a team
//     directory its record still names are not its own.
//
// Every doubt keeps the task: bringing back a deleted task costs a second
// deletion, and dropping a live one loses it.

// emptyGrace is how long a session must keep running with an emptied task list
// before its tasks count as deleted rather than cleaned up at exit.
const emptyGrace = time.Minute

// settleWait pauses when a list has just been partly emptied, so a snapshot
// that lands in the middle of an exit cleanup sees it finish. It runs at most
// once a pass, and before the pass reads the store it will write back, so it
// adds no window for overwriting a newer record. A seam for tests.
var settleWait = func() { time.Sleep(200 * time.Millisecond) }

// taskState is what one snapshot concludes about a session's tasks: the
// fields of the same names on Record.
type taskState struct {
	Proc       string
	Tasks      []Task
	SeenTasks  []string
	EmptySince time.Time
}

// liveHolders counts the running processes registered for each session id.
func liveHolders(p Paths) map[string]int {
	out := map[string]int{}
	entries, err := os.ReadDir(p.registryDir())
	if err != nil {
		return out
	}
	for _, de := range entries {
		name, ok := strings.CutSuffix(de.Name(), ".json")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		if e, ok := ReadEntry(p, pid); ok && e.Live {
			out[e.SessionID]++
		}
	}
	return out
}

// canJudge reports whether a task missing from dir, compared with prior, can
// be put down to the process e.
func canJudge(p Paths, e RegistryEntry, prior *Record, dir string, holders int) bool {
	if prior == nil || holders > 1 || !sameProcess(prior.Proc, e) {
		return false
	}
	own := TaskDirFor(p, e.SessionID)
	return dir == own || !isDir(own)
}

// partlyEmptied lists the live sessions whose task list has lost some tasks
// and kept others since their last snapshot.
func partlyEmptied(p Paths, store map[string]*Record) map[string]bool {
	live, holders := readLiveRegistry(p)
	return partlyEmptiedFor(p, live, holders, store)
}

func partlyEmptiedFor(p Paths, live []RegistryEntry, holders map[string]int, store map[string]*Record) map[string]bool {
	out := map[string]bool{}
	for _, e := range live {
		prior := store[e.SessionID]
		if prior == nil || !canJudge(p, e, prior, prior.TaskDir, holders[e.SessionID]) {
			continue
		}
		present, err := taskIDsIn(prior.TaskDir)
		if err == nil && len(present) > 0 && len(missingFrom(prior.SeenTasks, present)) > 0 {
			out[e.SessionID] = true
		}
	}
	return out
}

// reconcileTasks folds the task directory's current contents into the prior
// record, dropping the tasks the running process deleted. prior may be nil.
// holders is how many processes run the session, and settled says its list was
// already partly emptied before this pass's settleWait.
func reconcileTasks(p Paths, e RegistryEntry, prior *Record, dir string, holders int, settled bool, now time.Time) taskState {
	// Names before bodies: a task deleted between the two reads is then one
	// this process had, so the next snapshot can drop it.
	present, err := taskIDsIn(dir)
	live := ReadTaskDir(dir)
	fresh := taskState{Proc: procKey(e), Tasks: live, SeenTasks: present}
	if holders > 1 {
		fresh.Proc = ""
	}
	if prior == nil {
		return fresh
	}
	fresh.Tasks = mergeTasks(prior.Tasks, live)
	if !canJudge(p, e, prior, dir, holders) && dir != "" {
		return fresh
	}
	keep := taskState{Proc: prior.Proc, Tasks: fresh.Tasks, SeenTasks: prior.SeenTasks, EmptySince: prior.EmptySince}
	if dir == "" || err != nil {
		return keep
	}
	if dir != prior.TaskDir {
		return fresh
	}
	gone := missingFrom(prior.SeenTasks, present)
	switch {
	case len(gone) == 0:
		return fresh
	case len(present) == 0:
		if keep.EmptySince.IsZero() {
			keep.EmptySince = now
		}
		if now.Sub(keep.EmptySince) < emptyGrace {
			return keep
		}
	case !settled:
		// Went missing during this pass: the next snapshot judges it.
		return keep
	}
	if !stillRunning(p, e) {
		return keep
	}
	fresh.Tasks = slices.DeleteFunc(fresh.Tasks, func(t Task) bool { return slices.Contains(gone, t.ID) })
	return fresh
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
