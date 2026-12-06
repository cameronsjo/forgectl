package resume

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// Modes is what a session's transcript last recorded about the modes a
// resume carries.
type Modes struct {
	// PermissionMode is the last non-empty top-level permissionMode, or ""
	// when none is recorded. It is transcript text, returned as found and NOT
	// validated: a caller must check it against Claude Code's known modes
	// (launch.CarryPermissionMode does) before it reaches an argv.
	PermissionMode string
	// CodeMode is true when the session's last repl-mode record turned Code
	// Mode on.
	CodeMode bool
}

// ReadModes reads a session's transcript once for both modes. Every field is
// zero when the transcript cannot be found or read, or is not a regular file.
//
// The transcript selects an execution mode on resume: anything that can
// write it can turn Code Mode on (never off: a missing or unreadable
// transcript leaves the variable unset).
func ReadModes(p Paths, id, cwd string) Modes {
	path := transcriptPath(p, id, cwd, nil)
	if path == "" {
		return Modes{}
	}
	f, err := openRegular(path)
	if err != nil {
		return Modes{}
	}
	defer func() { _ = f.Close() }()
	return lastModes(f, id)
}

// errNotRegular reports a transcript path that is not a regular file.
var errNotRegular = errors.New("not a regular file")

// openRegular opens path only when it is a regular file (a symlink to one
// counts). The open does not block on a FIFO, and the type is checked on the
// open handle, so a FIFO placed at the path, even between a check and the
// open, cannot hang the reader. Every transcript and history read goes
// through it.
func openRegular(path string) (*os.File, error) {
	f, err := openNonblock(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: path, Err: errNotRegular}
	}
	return f, nil
}

// lastModes streams r once and keeps the last value of each mode. A
// substring pre-filter keeps it to one JSON decode per candidate line, as
// readTranscript does, and only top-level fields are decoded, so a key or a
// "repl-mode" string nested in a message body or a tool's input is never
// taken for the session's own. It reads the whole transcript, because the
// modes it wants are the latest ones.
//
// Permission mode: sidechain records (a subagent's turns) are skipped, since
// their mode is the subagent's, not the session's. A line over the read
// buffer is skipped by forEachLine; the dedicated permission-mode record is
// always short.
//
// Code Mode: only repl-mode records for session id count, and the last one
// wins, as in Claude Code's own loader.
func lastModes(r io.Reader, id string) Modes {
	var m Modes
	forEachLine(r, func(line []byte) bool {
		if bytes.Contains(line, []byte(`"permissionMode"`)) {
			var rec permissionModeRecord
			if json.Unmarshal(line, &rec) == nil && !rec.IsSidechain && rec.PermissionMode != "" {
				m.PermissionMode = rec.PermissionMode
			}
		}
		if bytes.Contains(line, []byte(`"repl-mode"`)) {
			var rec replModeRecord
			if json.Unmarshal(line, &rec) == nil && rec.Type == "repl-mode" && rec.ReplMode != nil && rec.SessionID == id {
				m.CodeMode = *rec.ReplMode
			}
		}
		return false
	})
	return m
}
