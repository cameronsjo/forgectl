package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Harness names the agent CLI a worker runs, which picks its Adapter.
type Harness string

const (
	HarnessClaude Harness = "claude"
	HarnessCodex  Harness = "codex"
	HarnessPi     Harness = "pi"
	HarnessPane   Harness = "pane"
)

// WorkerState is a worker's coarse activity as forgectl last saw it.
type WorkerState string

const (
	StateUnknown WorkerState = "unknown"
	StateAbsent  WorkerState = "absent"
	StateIdle    WorkerState = "idle"
	StateBusy    WorkerState = "busy"
	StateWaiting WorkerState = "waiting"
)

// Worker is one roster entry. It is the messaging slice of the ledger entry
// #536 T1 writes; that ledger can embed or replace this record.
type Worker struct {
	Name        string  `json:"name"`
	Harness     Harness `json:"harness"`
	Worktree    string  `json:"worktree"`
	Coordinator bool    `json:"coordinator,omitempty"`
	// Launch identifies the launch that wrote this row (EnvLaunch). Turn
	// events from any other launch are ignored.
	Launch string `json:"launch,omitempty"`
	// OwnerSession is the Claude session id of the coordinator that launched
	// this worker, whose event feed gets the worker's transitions. Empty on
	// the coordinator's own row, for a launcher whose id is unknown, and on a
	// row from before the field.
	OwnerSession string `json:"owner_session,omitempty"`
	// Reported is the brief markers of the REPORT lines this worker ended a
	// turn with (ReportMarker), oldest first and at most maxReported, so one
	// report counts once.
	Reported []string `json:"reported_markers,omitempty"`
	// ReportedLast is set while the worker's latest turn is the one that ended
	// with a new report. The next prompt or wait clears it; Reported stays.
	ReportedLast bool `json:"reported_last,omitempty"`
	// Owed is the transitions not yet known to be in the owner's event feed,
	// oldest first and at most one of each kind. Each is saved with the state
	// that made it and removed once the feed has it.
	Owed []OwedEvent `json:"owed,omitempty"`
	// Socket is the claude inbox socket when known directly (the coordinator's
	// own CLAUDE_CODE_MESSAGING_SOCKET, or a worker's, which its turn hook
	// reports), or the pi extension's socket.
	Socket string `json:"socket,omitempty"`
	// ThreadID is the codex thread, learned from its first turn-complete notify.
	ThreadID string `json:"thread_id,omitempty"`
	// DetachedTo is another codex thread that finished a turn in this worker
	// since ThreadID last did. The operator may have run /new there, which
	// leaves ThreadID abandoned, so nothing is delivered until a turn on
	// ThreadID clears it (forgectl#1254).
	DetachedTo string      `json:"detached_to,omitempty"`
	PaneID     string      `json:"pane_id,omitempty"`
	State      WorkerState `json:"state,omitempty"`
	StateAt    time.Time   `json:"state_at"`
	// Watchers get one notice from forgectl when this worker next goes idle.
	Watchers []string `json:"watchers,omitempty"`
}

// OwedEvent is one transition still to be written to the owner's feed. ID
// tells it from a later one of the same kind.
type OwedEvent struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// maxReported bounds Worker.Reported.
const maxReported = 32

// Owe adds an event of kind to w.Owed. It takes the place of one already owed
// of that kind, so a feed that stays broken cannot grow the row.
func (w *Worker) Owe(kind string) {
	owed := make([]OwedEvent, 0, len(w.Owed)+1)
	for _, o := range w.Owed {
		if o.Kind != kind {
			owed = append(owed, o)
		}
	}
	w.Owed = append(owed, OwedEvent{ID: newID(), Kind: kind})
}

// ErrUnknownWorker is returned for a name that is not in the roster.
var ErrUnknownWorker = errors.New("unknown worker")

// Roster is the address book the Service reads and updates.
type Roster interface {
	Get(name string) (Worker, error)
	List() ([]Worker, error)
	Put(w Worker) error
	Update(name string, fn func(*Worker) error) error
}

// FileRoster keeps the roster as roster.json in a ledger directory. Writes
// hold an exclusive lock and replace the file atomically; reads need no lock.
type FileRoster struct {
	Dir string
}

type rosterFile struct {
	V       int      `json:"v"`
	Workers []Worker `json:"workers"`
}

func (r FileRoster) path() string     { return filepath.Join(r.Dir, "roster.json") }
func (r FileRoster) lockPath() string { return filepath.Join(r.Dir, "roster.lock") }

func (r FileRoster) load() (rosterFile, error) {
	data, err := os.ReadFile(r.path())
	if errors.Is(err, fs.ErrNotExist) {
		return rosterFile{V: 1}, nil
	}
	if err != nil {
		return rosterFile{}, err
	}
	var f rosterFile
	if err := json.Unmarshal(data, &f); err != nil {
		return rosterFile{}, fmt.Errorf("roster %s: %w", r.path(), err)
	}
	return f, nil
}

func (r FileRoster) save(f rosterFile) error {
	// termsafe:allow-raw-json roster.json, written to a 0600 file and never rendered
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(r.path(), append(data, '\n'))
}

// Get returns the named worker or ErrUnknownWorker.
func (r FileRoster) Get(name string) (Worker, error) {
	f, err := r.load()
	if err != nil {
		return Worker{}, err
	}
	for _, w := range f.Workers {
		if w.Name == name {
			return w, nil
		}
	}
	return Worker{}, fmt.Errorf("%w: %s", ErrUnknownWorker, quoteTrunc(name))
}

// List returns every worker in roster order.
func (r FileRoster) List() ([]Worker, error) {
	f, err := r.load()
	if err != nil {
		return nil, err
	}
	return f.Workers, nil
}

// Put adds a worker or replaces the one with the same name.
func (r FileRoster) Put(w Worker) error {
	if err := ValidateName(w.Name); err != nil {
		return err
	}
	return r.locked(func(f *rosterFile) error {
		for i := range f.Workers {
			if f.Workers[i].Name == w.Name {
				f.Workers[i] = w
				return nil
			}
		}
		f.Workers = append(f.Workers, w)
		return nil
	})
}

// Register records a launch: w replaces any entry of its name, since a
// relaunch is a new session with no thread, state or watchers yet, and
// coordinator is added only when its name is absent, so what workers recorded
// on it (a --watch) survives the next launch. One lock covers both, so
// launches side by side cannot drop each other's entries.
func (r FileRoster) Register(coordinator, w Worker) error {
	for _, name := range []string{coordinator.Name, w.Name} {
		if err := ValidateName(name); err != nil {
			return err
		}
	}
	if w.Name == coordinator.Name {
		return fmt.Errorf("%w %s is the coordinator's", ErrBadName, quoteTrunc(w.Name))
	}
	return r.locked(func(f *rosterFile) error {
		kept := make([]Worker, 0, len(f.Workers)+2)
		known := false
		for _, e := range f.Workers {
			if e.Name == w.Name {
				continue
			}
			known = known || e.Name == coordinator.Name
			kept = append(kept, e)
		}
		if !known {
			kept = append(kept, coordinator)
		}
		f.Workers = append(kept, w)
		return nil
	})
}

// Update applies fn to the named worker under the roster lock.
func (r FileRoster) Update(name string, fn func(*Worker) error) error {
	return r.locked(func(f *rosterFile) error {
		for i := range f.Workers {
			if f.Workers[i].Name == name {
				return fn(&f.Workers[i])
			}
		}
		return fmt.Errorf("%w: %s", ErrUnknownWorker, quoteTrunc(name))
	})
}

func (r FileRoster) locked(fn func(*rosterFile) error) error {
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(r.lockPath(), lockWait)
	if err != nil {
		return fmt.Errorf("roster lock: %w", err)
	}
	defer unlock()
	f, err := r.load()
	if err != nil {
		return err
	}
	if err := fn(&f); err != nil {
		return err
	}
	f.V = 1
	return r.save(f)
}

// writeFileAtomic writes data beside path and renames it into place, mode 0600.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(name, path); err != nil {
		cleanup()
		return err
	}
	return nil
}
