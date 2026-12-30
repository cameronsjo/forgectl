// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package resume

import (
	"context"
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

// ParkedMark records that `resume park` stopped a session.
type ParkedMark struct {
	ID       string    `json:"id"`
	Cwd      string    `json:"cwd"`
	ParkedAt time.Time `json:"parked_at"`
	// Pid and ProcStart name the process that was stopped, so any other live
	// process running the session is a resume.
	Pid       int    `json:"pid"`
	ProcStart string `json:"proc_start"`
}

// ParkedPath is the file that holds a session's parked mark.
func ParkedPath(storeDir, id string) string {
	return filepath.Join(parkedDir(storeDir), id+".json")
}

func parkedDir(storeDir string) string { return filepath.Join(storeDir, "parked") }

// MarkParked puts a session on the parked list.
func MarkParked(storeDir string, m ParkedMark) error {
	if storeDir == "" {
		return errors.New("no forgectl state directory for the parked list")
	}
	if !validSessionID(m.ID) {
		return fmt.Errorf("refusing to park invalid session id %q", m.ID)
	}
	return writeRecord(parkedDir(storeDir), m.ID, m)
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
	if err := saveSync(tmp); err != nil {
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

// saveWrite, saveSync, saveClose, and saveChmod are writeRecord's temp-file
// operations, seamed so tests can inject *PathError failures and verify
// source-level termsafe escaping.
var (
	saveWrite = (*os.File).Write
	saveSync  = (*os.File).Sync
	saveClose = (*os.File).Close
	saveChmod = os.Chmod
)

// LoadParked reads the parked list, keyed by session id. A file that does not
// parse, or names another session than its file name, is skipped.
func LoadParked(storeDir string) map[string]ParkedMark {
	out := map[string]ParkedMark{}
	if storeDir == "" {
		return out
	}
	entries, err := os.ReadDir(parkedDir(storeDir))
	if err != nil {
		return out
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validSessionID(id) {
			continue
		}
		if m, ok := loadParkedMark(storeDir, id); ok {
			out[id] = m
		}
	}
	return out
}

func loadParkedMark(storeDir, id string) (ParkedMark, bool) {
	data, err := os.ReadFile(ParkedPath(storeDir, id)) // #nosec G304 -- id is validated to be a session-id shape
	if err != nil {
		return ParkedMark{}, false
	}
	var m ParkedMark
	if json.Unmarshal(data, &m) != nil || m.ID != id || m.ParkedAt.IsZero() {
		return ParkedMark{}, false
	}
	return m, true
}

// Unmark takes a session off the parked list. One that is not on it is success.
func Unmark(storeDir, id string) error {
	if storeDir == "" || !validSessionID(id) {
		return fmt.Errorf("refusing to unpark invalid session id %q", id)
	}
	if err := os.Remove(ParkedPath(storeDir, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("take %s off the parked list: %w", id, termsafe.Error(err))
	}
	return nil
}

// unmarkResumedFrom drops the mark of a session that a live process other than
// the parked one now runs, removing it from both disk and the in-memory parked
// map. A stale dead registry entry left by the stopped process changes nothing.
func unmarkResumedFrom(storeDir string, parked map[string]ParkedMark, e RegistryEntry) error {
	if !e.Live {
		return nil
	}
	m, ok := parked[e.SessionID]
	if !ok || (e.Pid == m.Pid && e.ProcStart == m.ProcStart) {
		return nil
	}
	delete(parked, e.SessionID)
	return Unmark(storeDir, e.SessionID)
}

// LockSessions takes the lock that restart, park and unpark share.
func LockSessions(p Paths) (release func(), err error) { return lockRestart(p.StoreDir) }

// WaitUnparked waits until a process runs each session and takes it off the
// parked list. It returns the ones that did not start within limit, and an
// error for each that runs but could not be taken off.
func WaitUnparked(ctx context.Context, p Paths, sessions []Session, limit time.Duration) ([]Session, error) {
	deadline := time.Now().Add(limit)
	var errs []error
	for {
		sessions = slices.DeleteFunc(slices.Clone(sessions), func(s Session) bool {
			_, live := LiveSession(p, s.ID)
			if live {
				errs = append(errs, Unmark(p.StoreDir, s.ID))
			}
			return live
		})
		if len(sessions) == 0 || !time.Now().Before(deadline) || SleepContext(ctx, DefaultRestartTick) != nil {
			return sessions, errors.Join(errs...)
		}
	}
}
