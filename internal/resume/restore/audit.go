// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// AuditFile is the audit trail's name in the restore directory.
const AuditFile = "audit.jsonl"

// auditLineCap bounds one audit line read back.
const auditLineCap = 64 << 10

// AuditEntry is one session's line in a run.
type AuditEntry struct {
	RunID    string `json:"run_id"`
	Time     string `json:"time"`
	Machine  string `json:"machine"`
	Actor    string `json:"actor"`
	Harness  string `json:"harness"`
	Session  string `json:"session"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
	Terminal string `json:"terminal,omitempty"`
	// From is the old terminal the session was restored or dismissed from.
	From string `json:"from,omitempty"`
}

// AppendAudit appends entries to <dir>/audit.jsonl (0600, no symlink).
func AppendAudit(dir string, entries []AuditEntry) error {
	if len(entries) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	f, err := openAppendNoFollow(filepath.Join(dir, AuditFile))
	if err != nil {
		return fmt.Errorf("open the restore audit: %w", termsafe.Error(err))
	}
	w := bufio.NewWriter(f)
	// termsafe:allow-raw-json persisted audit record, never command output; --history re-encodes through termsafe
	enc := json.NewEncoder(w)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			_ = f.Close() // the encode error is the one to report
			return fmt.Errorf("write the restore audit: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close() // the flush error is the one to report
		return fmt.Errorf("write the restore audit: %w", termsafe.Error(err))
	}
	return f.Close()
}

// ReadAudit returns the last limit entries (all when limit <= 0). A missing file
// is an empty history; an unreadable line is skipped.
func ReadAudit(dir string, limit int) ([]AuditEntry, error) {
	f, err := os.Open(filepath.Join(dir, AuditFile)) // #nosec G304 -- fixed name under forgectl's own state dir
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the restore audit: %w", termsafe.Error(err))
	}
	defer func() { _ = f.Close() }() // read-only
	var out []AuditEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), auditLineCap)
	for sc.Scan() {
		var e AuditEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.RunID != "" {
			out = append(out, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the restore audit: %w", err)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}
