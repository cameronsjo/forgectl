package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Codex records each session in a rollout file,
// <CODEX_HOME>/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl: a session_meta
// line, then one line per event. forgectl reads it to learn a codex worker's
// turns and tokens, since codex takes no session id at launch and has no
// per-worker hook (forgectl#1241). The shapes here were captured from
// codex-cli 0.180.0; 0.162.1 writes the same line types.

// maxRolloutLine bounds one rollout line held in memory. A longer line is
// skipped: the events read here are far smaller, and a line this size is tool
// output or an attachment.
const maxRolloutLine = 4 << 20

// ErrNoCodexSession reports that no rollout belongs to the worker.
var ErrNoCodexSession = errors.New("no codex session file for this worker")

// CodexTokens are token counts as codex reports them. CachedInput is part of
// Input, and ReasoningOutput part of Output.
type CodexTokens struct {
	Input           int64 `json:"input_tokens"`
	CachedInput     int64 `json:"cached_input_tokens"`
	Output          int64 `json:"output_tokens"`
	ReasoningOutput int64 `json:"reasoning_output_tokens"`
	Total           int64 `json:"total_tokens"`
}

func (t *CodexTokens) add(o CodexTokens) {
	t.Input += o.Input
	t.CachedInput += o.CachedInput
	t.Output += o.Output
	t.ReasoningOutput += o.ReasoningOutput
	t.Total += o.Total
}

// The states of a codex turn.
const (
	CodexTurnWorking = "working"
	CodexTurnDone    = "done"
	// CodexTurnFailed is a turn codex ended with an error, such as a full
	// context window.
	CodexTurnFailed = "failed"
	// CodexTurnAborted is a turn codex says was interrupted, or one with no
	// end recorded before the next turn started.
	CodexTurnAborted = "aborted"
)

// CodexTurn is one turn of a codex session.
type CodexTurn struct {
	ID        string      `json:"id"`
	State     string      `json:"state"`
	StartedAt time.Time   `json:"started_at"`
	EndedAt   *time.Time  `json:"ended_at,omitempty"`
	Tokens    CodexTokens `json:"tokens"`
}

// CodexSession is what a rollout says about its session.
type CodexSession struct {
	// Models are the models the turns ran on, in first-use order, as the file
	// spells them.
	Models []string
	Tokens CodexTokens
	Turns  []CodexTurn
}

// rolloutLine is the envelope of every rollout line.
type rolloutLine struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// rolloutMeta is the part of session_meta that says whose session it is.
type rolloutMeta struct {
	Timestamp    time.Time       `json:"timestamp"`
	CWD          string          `json:"cwd"`
	Source       json.RawMessage `json:"source"`
	ThreadSource string          `json:"thread_source"`
}

// interactive reports whether the session is one a person or forgectl started
// in a terminal. The TUI records the source "vscode" (it runs through codex's
// app server), so the test is for what it is not: a `codex exec` a worker ran
// itself, or a subagent, whose source is an object.
func (m rolloutMeta) interactive() bool {
	var source string
	if len(m.Source) > 0 && json.Unmarshal(m.Source, &source) != nil {
		return false
	}
	return source != "exec" && m.ThreadSource != "subagent"
}

// FindCodexRollout returns the rollout of the newest interactive codex session
// started in worktree at or after since, and how many older ones match too: a
// `/new` in the worker starts another session. codexHome is the worker's
// CODEX_HOME. It returns ErrNoCodexSession when none matches.
func FindCodexRollout(codexHome, worktree string, since time.Time) (path string, older int, err error) {
	files, err := rolloutsSince(filepath.Join(codexHome, "sessions"), since)
	if err != nil {
		return "", 0, err
	}
	var newest time.Time
	matches := 0
	for _, f := range files {
		m, ok := readRolloutMeta(f)
		if !ok || !m.interactive() || m.Timestamp.Before(since) || !sameDir(m.CWD, worktree) {
			continue
		}
		matches++
		if path == "" || m.Timestamp.After(newest) {
			path, newest = f, m.Timestamp
		}
	}
	if path == "" {
		return "", 0, ErrNoCodexSession
	}
	return path, matches - 1, nil
}

// rolloutsSince lists the rollout files in the day directories that can hold a
// session started at or after since. Codex names the directories by local
// date, so one day earlier is read too. A missing root is no files.
func rolloutsSince(root string, since time.Time) ([]string, error) {
	// WalkDir does not follow a root that is itself a symlink.
	if target, err := filepath.EvalSymlinks(root); err == nil {
		root = target
	}
	first := since.Local().AddDate(0, 0, -1).Format("2006/01/02")
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil || rel == "." {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			// A prefix compare keeps the year and month above a kept day.
			if n := min(len(rel), len(first)); rel[:n] < first[:n] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list codex sessions: %w", err)
	}
	return out, nil
}

// readRolloutMeta reads a rollout's first line.
func readRolloutMeta(path string) (rolloutMeta, bool) {
	f, err := os.Open(path) //nolint:gosec // G304: a rollout under the worker's own CODEX_HOME
	if err != nil {
		return rolloutMeta{}, false
	}
	defer func() { _ = f.Close() }()
	line, err := readRolloutLine(bufio.NewReader(f))
	if err != nil && !errors.Is(err, io.EOF) {
		return rolloutMeta{}, false
	}
	var l rolloutLine
	var m rolloutMeta
	if json.Unmarshal(line, &l) != nil || l.Type != "session_meta" || json.Unmarshal(l.Payload, &m) != nil {
		return rolloutMeta{}, false
	}
	return m, true
}

// sameDir reports whether a and b name one directory, by spelling or once
// their symlinks are resolved.
func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// ReadCodexRollout reads a session's turns and tokens. A line it cannot parse
// is skipped, since the last one may be half written while the worker runs.
//
// Tokens are the sum of the token_usage_record lines, one per model response.
// The running total in token_count events is not used: codex overwrites it with
// the window size when the context overflows, and a fork's continues its
// parent's.
func ReadCodexRollout(path string) (CodexSession, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a rollout FindCodexRollout returned
	if err != nil {
		return CodexSession{}, fmt.Errorf("read codex session: %w", err)
	}
	defer func() { _ = f.Close() }()

	var s CodexSession
	r := bufio.NewReader(f)
	for {
		line, err := readRolloutLine(r)
		if bytes.Contains(line, []byte(`"event_msg"`)) || bytes.Contains(line, []byte(`"turn_context"`)) || bytes.Contains(line, []byte(`"token_usage_record"`)) {
			var l rolloutLine
			if json.Unmarshal(line, &l) == nil {
				s.apply(l)
			}
		}
		if errors.Is(err, io.EOF) {
			return s, nil
		}
		if err != nil {
			return CodexSession{}, fmt.Errorf("read codex session: %w", err)
		}
	}
}

// apply folds one line into s.
func (s *CodexSession) apply(l rolloutLine) {
	var p struct {
		Type   string          `json:"type"`
		TurnID string          `json:"turn_id"`
		Model  string          `json:"model"`
		Usage  CodexTokens     `json:"usage"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return
	}
	if l.Type == "turn_context" {
		for _, m := range s.Models {
			if m == p.Model {
				return
			}
		}
		if p.Model != "" {
			s.Models = append(s.Models, p.Model)
		}
		return
	}
	if l.Type == "token_usage_record" {
		s.Tokens.add(p.Usage)
		for i := len(s.Turns) - 1; i >= 0; i-- {
			if s.Turns[i].ID == p.TurnID {
				s.Turns[i].Tokens.add(p.Usage)
				break
			}
		}
		return
	}
	if l.Type != "event_msg" {
		return
	}
	var open *CodexTurn
	if n := len(s.Turns); n > 0 && s.Turns[n-1].State == CodexTurnWorking {
		open = &s.Turns[n-1]
	}
	switch p.Type {
	case "task_started", "turn_started":
		if open != nil {
			open.State = CodexTurnAborted
		}
		s.Turns = append(s.Turns, CodexTurn{ID: p.TurnID, State: CodexTurnWorking, StartedAt: l.Timestamp})
	case "task_complete", "turn_complete", "turn_aborted":
		// An end that names another turn is not this one's.
		if open == nil || p.TurnID != "" && open.ID != "" && p.TurnID != open.ID {
			return
		}
		at := l.Timestamp
		open.EndedAt = &at
		switch {
		case p.Type == "turn_aborted":
			open.State = CodexTurnAborted
		case len(p.Error) > 0 && string(p.Error) != "null":
			open.State = CodexTurnFailed
		default:
			open.State = CodexTurnDone
		}
	}
}

// readRolloutLine returns the next line without its newline, or nil for one
// over maxRolloutLine. The error is io.EOF with the last line.
func readRolloutLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	over := false
	for {
		part, err := r.ReadSlice('\n')
		if !over {
			line = append(line, part...)
			if len(line) > maxRolloutLine {
				line, over = nil, true
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimSuffix(line, []byte("\n")), err
	}
}
