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
	return ReadModesFor(p, id, cwd, true)
}

// ReadModesFor is ReadModes with an opt-in permission-mode lookup. Callers
// without --keep-permission-mode pass wantPerm=false so a resume does not scan
// older chunks once the latest repl-mode record near EOF has been found.
func ReadModesFor(p Paths, id, cwd string, wantPerm bool) Modes {
	path := transcriptPath(p, id, cwd, nil)
	if path == "" {
		return Modes{}
	}
	f, err := openRegular(path)
	if err != nil {
		return Modes{}
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return Modes{}
	}
	return lastModesFile(f, fi.Size(), id, wantPerm, reverseModesChunkSize)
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

// reverseModesChunkSize is the backward ReadAt window after the initial
// transcriptTailSize (256 KiB) tail probe in lastModesFile.
const reverseModesChunkSize = 1 << 20 // 1 MiB

// lastModesFile scans f backwards from size so large transcripts (tens to
// hundreds of megabytes) resolve their latest modes from the tail in <1 ms
// while still walking all the way to byte 0 whenever a mode was only written
// early in the session. Lines over transcriptBufSize are skipped, matching
// forEachLine and lastModes.
func lastModesFile(f io.ReaderAt, size int64, id string, wantPerm bool, maxChunk int64) Modes {
	if size <= 0 || maxChunk <= 0 {
		return Modes{}
	}
	var (
		m             Modes
		haveCode      bool
		havePerm      = !wantPerm
		carry         []byte
		carryOverlong bool
	)
	inspectLine := func(line []byte) {
		if len(line) == 0 || len(line) > transcriptBufSize {
			return
		}
		if !havePerm && bytes.Contains(line, []byte(`"permissionMode"`)) {
			var rec permissionModeRecord
			if json.Unmarshal(line, &rec) == nil && !rec.IsSidechain && rec.PermissionMode != "" {
				m.PermissionMode = rec.PermissionMode
				havePerm = true
			}
		}
		if !haveCode && bytes.Contains(line, []byte(`"repl-mode"`)) {
			var rec replModeRecord
			if json.Unmarshal(line, &rec) == nil && rec.Type == "repl-mode" && rec.ReplMode != nil && rec.SessionID == id {
				m.CodeMode = *rec.ReplMode
				haveCode = true
			}
		}
	}

	firstWindow := min(int64(transcriptTailSize), maxChunk)
	buf := make([]byte, max(maxChunk, firstWindow))
	var seam [transcriptBufSize]byte

	end := size
	first := true
	for end > 0 && (!haveCode || !havePerm) {
		win := maxChunk
		if first {
			win = firstWindow
			first = false
		}
		off := max(end-win, 0)
		chunk := buf[:end-off]
		n, err := f.ReadAt(chunk, off)
		if err != nil && (!errors.Is(err, io.EOF) || n != len(chunk)) {
			return Modes{}
		}
		end = off

		lastNL := bytes.LastIndexByte(chunk, '\n')
		if lastNL < 0 {
			if !carryOverlong {
				if len(chunk)+len(carry) > transcriptBufSize {
					carry = carry[:0]
					carryOverlong = true
				} else if off == 0 {
					total := copy(seam[:], chunk)
					total += copy(seam[total:], carry)
					inspectLine(seam[:total])
					carry = carry[:0]
				} else {
					next := make([]byte, len(chunk)+len(carry))
					copy(next, chunk)
					copy(next[len(chunk):], carry)
					carry = next
				}
			}
			continue
		}

		// Complete the line that straddled the boundary into the newer chunk.
		tail := chunk[lastNL+1:]
		if !carryOverlong && len(tail)+len(carry) <= transcriptBufSize {
			total := copy(seam[:], tail)
			total += copy(seam[total:], carry)
			inspectLine(seam[:total])
		}
		carry = carry[:0]
		carryOverlong = false
		if haveCode && havePerm {
			break
		}

		rest := chunk[:lastNL+1]
		middle := rest
		if off > 0 {
			firstNL := bytes.IndexByte(rest, '\n')
			head := rest[:firstNL+1]
			if len(head) > transcriptBufSize {
				carryOverlong = true
			} else {
				carry = append(carry[:0], head...)
			}
			middle = rest[firstNL+1:]
		}
		if len(middle) == 0 {
			continue
		}
		needPermHere := !havePerm && bytes.Contains(middle, []byte(`"permissionMode"`))
		needCodeHere := !haveCode && bytes.Contains(middle, []byte(`"repl-mode"`))
		if !needPermHere && !needCodeHere {
			continue
		}
		for len(middle) > 0 && (!haveCode || !havePerm) {
			// middle ends with '\n'; find the start of its last line.
			prevNL := bytes.LastIndexByte(middle[:len(middle)-1], '\n')
			line := middle[prevNL+1:]
			middle = middle[:prevNL+1]
			inspectLine(line)
		}
	}
	return m
}
