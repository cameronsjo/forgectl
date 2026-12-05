package resume

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
)

// CodeModeEnv is the variable that turns on Claude Code's experimental Code
// Mode. Claude Code refuses to resume a session that was started in Code Mode
// unless the resuming process has it set to 1 (cameronsjo/forgectl#1534).
const CodeModeEnv = "CLAUDE_CODE_EXPERIMENTAL_CODE_MODE"

// replModeRecord is the transcript line Claude Code writes for Code Mode
// (measured on 2.1.337): `{"type":"repl-mode","replMode":true,"sessionId":"…"}`.
// A session started with Code Mode on writes it with true; a session that
// leaves Code Mode writes it again with false; a session that never used Code
// Mode writes none. Claude Code's own loader keys the value by sessionId and
// keeps the last one, so this does too.
type replModeRecord struct {
	Type      string `json:"type"`
	ReplMode  *bool  `json:"replMode"`
	SessionID string `json:"sessionId"`
}

// InCodeMode reports whether the session's transcript last recorded Code
// Mode on. It is false when the transcript cannot be found or read, or
// records no Code Mode at all.
func InCodeMode(p Paths, id, cwd string) bool {
	path := transcriptPath(p, id, cwd, nil)
	if path == "" {
		return false
	}
	f, err := os.Open(path) // #nosec G304 -- resolved under the caller's own ~/.claude/projects
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return lastReplMode(f, id)
}

// lastReplMode streams r and keeps the last repl-mode record for session id.
// Like lastPermissionMode, a substring pre-filter keeps it to one JSON decode
// per candidate line, and only top-level fields are decoded, so a "repl-mode"
// string inside a message body is never taken for the record.
func lastReplMode(r io.Reader, id string) bool {
	on := false
	forEachLine(r, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"repl-mode"`)) {
			return false
		}
		var rec replModeRecord
		if json.Unmarshal(line, &rec) != nil || rec.Type != "repl-mode" || rec.ReplMode == nil || rec.SessionID != id {
			return false
		}
		on = *rec.ReplMode
		return false
	})
	return on
}
