package resume

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Record is one file in forgectl's snapshot store: everything about a session
// that Claude Code will not still be holding once the session exits.
//
// It is deliberately more than a task cache. Claude Code records the
// session-id → task-directory association NOWHERE durable (see tasks.go), so
// the store doubles as that index: the first Snapshot that observes a live
// session together with its task directory writes the pairing down, and every
// later Restore reads it back. That is the only reason task rescue survives a
// session whose task directory is not named after it.
type Record struct {
	ID         string    `json:"id"`
	Cwd        string    `json:"cwd,omitempty"`
	Name       string    `json:"name,omitempty"`
	NameSource string    `json:"name_source,omitempty"`
	Version    string    `json:"version,omitempty"`
	Branch     string    `json:"branch,omitempty"`
	TaskDir    string    `json:"task_dir,omitempty"`
	LastSeen   time.Time `json:"last_seen"`
	Tasks      []Task    `json:"tasks,omitempty"`

	// Proc, SeenTasks and EmptySince tell a task the session deleted from one
	// Claude Code cleaned up at exit; see deletions.go. Proc is the claude
	// process the last snapshot saw, SeenTasks the task ids it had in TaskDir,
	// and EmptySince when that list was first found empty.
	Proc       string    `json:"proc,omitempty"`
	SeenTasks  []string  `json:"seen_tasks,omitempty"`
	EmptySince time.Time `json:"empty_since,omitzero"`
}

// Task is one task body, carried both parsed (for display) and raw (for
// byte-faithful write-back). Restore replays Raw rather than re-encoding the
// parsed fields, so a field Claude Code adds in a later version survives a
// snapshot/restore round trip through a forgectl that never heard of it.
type Task struct {
	ID          string          `json:"id"`
	Subject     string          `json:"subject,omitempty"`
	Description string          `json:"description,omitempty"`
	ActiveForm  string          `json:"activeForm,omitempty"`
	Status      string          `json:"status,omitempty"`
	Blocks      []string        `json:"blocks,omitempty"`
	BlockedBy   []string        `json:"blockedBy,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

// loadOutcome says WHY a record did not load.
//
// The distinction exists for the orphan sweep, which DELETES what it judges to
// be debris. A file that cannot be READ is a transient environment failure — an
// I/O error, an ownership change, exhausted file descriptors — and the record
// may be perfectly good. A file that reads fine and does not PARSE is debris
// nothing will ever reclaim. Collapsing the two lets one bad moment on the
// volume make an entire directory of live records look like garbage, which is a
// whole-store blast radius from a condition that clears on its own.
type loadOutcome int

const (
	loadOK         loadOutcome = iota
	loadAbsent                 // no such file
	loadUnreadable             // the file is there and its bytes could not be read
	loadCorrupt                // the bytes were read and are not a usable record
)

// loadRecord reads one record and reports what happened.
func loadRecord(dir, id string) (*Record, loadOutcome) {
	if dir == "" {
		return nil, loadAbsent
	}
	if !validSessionID(id) {
		// A filename that is not a session id can never name a record, and no
		// future forgectl will read it either.
		return nil, loadCorrupt
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json")) // #nosec G304 -- id is validated to be a session-id shape
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, loadAbsent
	case err != nil:
		return nil, loadUnreadable
	}
	var r Record
	if json.Unmarshal(data, &r) != nil {
		return nil, loadCorrupt
	}
	// The id inside the file is a THIRD entry point, distinct from the
	// filename this function was handed. LoadAll keys its result on r.ID, so
	// a record whose body disagreed with its filename would put an
	// unvalidated string into Scan's session map — and from there into
	// transcript path joins and claude's argv, which is exactly the class the
	// admission checks in scanHistory and readRegistry close. Requiring the
	// two to agree validates the body and rejects a mismatch in one step.
	if r.ID != id {
		return nil, loadCorrupt
	}
	return &r, loadOK
}

// Load reads one session's record. The bool reports whether one existed; a
// record that will not parse reads as absent, since a corrupt cache should
// degrade to "not snapshotted yet" rather than fail the command.
func Load(dir, id string) (*Record, bool) {
	r, outcome := loadRecord(dir, id)
	return r, outcome == loadOK
}

// LoadAll reads every record in the store, keyed by session id.
func LoadAll(dir string) map[string]*Record {
	out := map[string]*Record{}
	if dir == "" {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if r, ok := Load(dir, id); ok {
			out[r.ID] = r
		}
	}
	return out
}

// loadForEntries reads only the records for the given live registry entries,
// avoiding an O(store) directory walk and thousands of dead-record reads on
// turns where pruning is throttled.
func loadForEntries(dir string, entries []RegistryEntry) map[string]*Record {
	out := make(map[string]*Record, len(entries))
	if dir == "" {
		return out
	}
	for _, e := range entries {
		if r, ok := Load(dir, e.SessionID); ok {
			out[r.ID] = r
		}
	}
	return out
}

// recordUnchanged reports whether rec holds the exact same persisted session
// and task state as prior while prior's LastSeen stamp is less than
// pruneInterval (24h) old, allowing Snapshot to skip a redundant atomic write.
func recordUnchanged(prior, rec *Record, now time.Time) bool {
	if prior == nil || prior.LastSeen.IsZero() {
		return false
	}
	age := now.Sub(prior.LastSeen)
	if age < 0 || age >= pruneInterval {
		return false
	}
	return prior.ID == rec.ID &&
		prior.Cwd == rec.Cwd &&
		prior.Name == rec.Name &&
		prior.NameSource == rec.NameSource &&
		prior.Version == rec.Version &&
		prior.Branch == rec.Branch &&
		prior.TaskDir == rec.TaskDir &&
		prior.Proc == rec.Proc &&
		prior.EmptySince.Equal(rec.EmptySince) &&
		slices.Equal(prior.SeenTasks, rec.SeenTasks) &&
		tasksEqual(prior.Tasks, rec.Tasks)
}

func tasksEqual(a, b []Task) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !jsonBytesEqual(a[i].Raw, b[i].Raw) ||
			a[i].ID != b[i].ID ||
			a[i].Subject != b[i].Subject ||
			a[i].Description != b[i].Description ||
			a[i].ActiveForm != b[i].ActiveForm ||
			a[i].Status != b[i].Status ||
			!slices.Equal(a[i].Blocks, b[i].Blocks) ||
			!slices.Equal(a[i].BlockedBy, b[i].BlockedBy) {
			return false
		}
	}
	return true
}

// jsonBytesEqual compares two JSON payloads ignoring insignificant ASCII
// whitespace outside string literals. Save uses json.MarshalIndent, which
// re-indents Task.Raw without changing tokens, whereas ReadTaskDir holds the
// task file's original bytes.
func jsonBytesEqual(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	ia, ib := 0, 0
	inStr := false
	for {
		if !inStr {
			for ia < len(a) && isJSONSpace(a[ia]) {
				ia++
			}
			for ib < len(b) && isJSONSpace(b[ib]) {
				ib++
			}
		}
		if ia >= len(a) || ib >= len(b) {
			return ia == len(a) && ib == len(b)
		}
		ca, cb := a[ia], b[ib]
		if ca != cb {
			return false
		}
		ia++
		ib++
		if inStr {
			switch ca {
			case '\\':
				if ia >= len(a) || ib >= len(b) || a[ia] != b[ib] {
					return false
				}
				ia++
				ib++
			case '"':
				inStr = false
			}
		} else if ca == '"' {
			inStr = true
		}
	}
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// Delete removes one session's record.
//
// An already-absent record is success, not an error. Delete is called from
// Prune, which runs inside a Stop hook at every turn end: two sessions ending
// on the same turn can both decide the same dead record should go, and the
// loser of that race must not report a failure for work that is done.
func Delete(dir, id string) error {
	if dir == "" {
		return fmt.Errorf("refusing to delete record %q: no store directory", id)
	}
	if !validSessionID(id) {
		return fmt.Errorf("refusing to delete record with invalid session id %q", id)
	}
	if err := os.Remove(filepath.Join(dir, id+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete record %s: %w", id, termsafe.Error(err))
	}
	return nil
}

// Save writes one record, replacing any previous one.
//
// The write is atomic (temp file in the same directory, then rename) because
// Save runs from a Stop hook at every turn end: a snapshot interrupted
// mid-write must not leave a truncated record where a complete one was.
func Save(dir string, r *Record) error {
	if !validSessionID(r.ID) {
		return fmt.Errorf("refusing to store record with invalid session id %q", r.ID)
	}
	return writeRecord(dir, r.ID, r)
}

// writeRecord atomically writes v as <dir>/<id>.json. The caller has
// validated id.
func writeRecord(dir, id string, v any) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create resume store %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	// termsafe:allow-raw-json persisted resume record, never command output
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	final := filepath.Join(dir, id+".json")
	tmp, err := os.CreateTemp(dir, id+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp record in %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := saveWrite(tmp, data); err != nil {
		_ = tmp.Close()
		return termsafe.Error(err)
	}
	if err := saveClose(tmp); err != nil {
		return termsafe.Error(err)
	}
	if err := saveChmod(tmpName, 0o600); err != nil {
		return termsafe.Error(err)
	}
	return termsafe.Error(os.Rename(tmpName, final))
}

// saveWrite, saveClose, and saveChmod are Save's temp-file operations, seamed
// so a test can fail each one: none fails on demand against a real file, even
// as root, and each failure's *PathError carries the store path Save must
// escape before returning it.
var (
	saveWrite = (*os.File).Write
	saveClose = (*os.File).Close
	saveChmod = os.Chmod
)

// mergeTasks folds live task bodies over previously snapshotted ones, keyed by
// task id.
//
// The direction is the whole point: Claude Code DELETES task files when a
// session ends, so a later snapshot legitimately sees fewer tasks than an
// earlier one. Dropping to the live set would quietly discard exactly the
// tasks the feature exists to rescue — so prior tasks are retained, and a
// live body only overwrites the stored one for the same id. Dropping a task the
// session itself deleted is reconcileTasks' job, which has the evidence.
func mergeTasks(prior, live []Task) []Task {
	if len(prior) == 0 {
		return live
	}
	byID := make(map[string]Task, len(prior)+len(live))
	order := make([]string, 0, len(prior)+len(live))
	for _, t := range prior {
		if _, seen := byID[t.ID]; !seen {
			order = append(order, t.ID)
		}
		byID[t.ID] = t
	}
	for _, t := range live {
		if _, seen := byID[t.ID]; !seen {
			order = append(order, t.ID)
		}
		byID[t.ID] = t
	}
	sortTaskIDs(order)
	out := make([]Task, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

// validSessionID guards every path built from an id AND every id that reaches
// claude's argv. Session ids are uuids and task-directory names are
// uuid-shaped; anything with a separator, a dot, or a non-uuid byte in it is
// not one, and must never reach filepath.Join.
//
// The leading-dash rejection is the argv half, and it is not theoretical: the
// hex-plus-dash charset alone admits "-c", "-d", and "-a", which reach
// `claude --resume <id>` as flag-shaped tokens. Whether claude's parser would
// actually treat one as a separate flag is unconfirmed — but the id is
// disk-sourced, the check costs nothing, and a real session id never starts
// with a dash.
func validSessionID(id string) bool {
	if id == "" || len(id) > 64 || id[0] == '-' {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'f', r >= 'A' && r <= 'F', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}
