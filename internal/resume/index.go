// Package resume reads the session records Claude Code leaves on disk and
// hands `forgectl resume` one list: every recent session across every repo,
// newest first, with the cwd, branch, and title needed to resume it.
//
// Session identity is durable in Claude Code's own files:
//
//   - ~/.claude/history.jsonl records every prompt with its sessionId, project
//     (= cwd) and timestamp;
//   - ~/.claude/projects/<slug>/<id>.jsonl carries cwd, gitBranch, version,
//     custom-title (written by /rename), and ai-title, including for sessions
//     created via /clear that never entered history.jsonl;
//   - ~/.claude/sessions/<pid>.json carries live process liveness, version, and
//     in-memory /rename names.
//
// Every entry point takes an explicit Paths, so the risk-bearing core never
// calls os.UserHomeDir() and the tests run against a fixture $HOME — the same
// shape as launch.resolve.
package resume

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Paths are the roots this package reads and writes. ClaudeHome is the
// ~/.claude tree Claude Code owns (read-only to us); StoreDir is forgectl's
// own state directory for the parked list and restart lock.
type Paths struct {
	ClaudeHome string
	StoreDir   string
}

// DefaultPaths resolves the real locations. It is the one place in the package
// that touches the environment; every other function takes Paths. Claude Code
// keeps its sessions under $CLAUDE_CONFIG_DIR when that is set, else
// ~/.claude (forgectl#1703).
func DefaultPaths() (Paths, error) {
	claudeHome, err := mail.ClaudeConfigDir(os.Getenv)
	if err != nil {
		return Paths{}, termsafe.Error(err)
	}
	store, err := config.ResumeStoreDir()
	if err != nil {
		return Paths{}, termsafe.Error(err)
	}
	return Paths{
		ClaudeHome: claudeHome,
		StoreDir:   store,
	}, nil
}

func (p Paths) historyPath() string { return filepath.Join(p.ClaudeHome, "history.jsonl") }
func (p Paths) projectsDir() string { return filepath.Join(p.ClaudeHome, "projects") }
func (p Paths) registryDir() string { return filepath.Join(p.ClaudeHome, "sessions") }

// Task is retained as an always-empty compatibility type on Session so picker
// and `resume ls --json` consumers continue to observe `"tasks": 0`.
type Task struct {
	ID string `json:"id"`
}

// Session is one merged record — everything the picker shows plus everything
// the resume action needs.
type Session struct {
	ID         string    `json:"id"`
	Cwd        string    `json:"cwd"`
	Name       string    `json:"name,omitempty"`
	NameSource string    `json:"name_source,omitempty"`
	Repo       string    `json:"repo,omitempty"`
	Branch     string    `json:"branch,omitempty"`
	LastPrompt string    `json:"last_prompt,omitempty"`
	LastActive time.Time `json:"last_active"`
	Version    string    `json:"version,omitempty"`
	Live       bool      `json:"live"`
	Pid        int       `json:"pid,omitempty"`
	Tasks      []Task    `json:"tasks,omitempty"`
	// ParkedAt is when `resume park` stopped the session; zero when it is not
	// parked or is running again.
	ParkedAt time.Time `json:"parked_at,omitzero"`

	enriched       bool
	fromTranscript bool
	rawHistory     []byte
}

// Name sources, in the precedence Scan applies (highest first). The source is
// carried alongside the name so the picker and `resume ls --json` can say
// where a label came from — an ai-title is a guess, a /rename name is not.
const (
	NameFromRename      = "rename"
	NameFromCustomTitle = "custom-title"
	NameFromAITitle     = "ai-title"
	NameFromLane        = "lane"
)

// Opts tunes a Scan.
type Opts struct {
	// Limit caps how many sessions are returned. Zero or negative means
	// DefaultLimit — a computed limit that reaches 0 yields a full page, not
	// an empty one, so callers deriving it should check. Ordering happens
	// BEFORE transcripts are opened, so a thousand-session corpus is not
	// parsed to show ten rows.
	//
	// Ordering is resumable-first, then newest-first WITHIN each group — not
	// newest-first overall. A running session sorts below an older resumable
	// one on purpose; see the sort in Scan.
	Limit int
	// Filter, when non-empty, keeps only sessions whose repo, name, cwd, or id
	// contains it (case-insensitive).
	Filter string
	// IncludeLive keeps sessions whose registry pid is still alive. The
	// picker wants them (shown, then refused with a clear reason); a
	// hypothetical batch caller might not.
	IncludeLive bool
	// LiveOnly and ParkedOnly each keep only the running, or only the parked,
	// sessions. Limit still applies.
	LiveOnly, ParkedOnly bool
	// ExactID short-circuits Scan when Filter names an existing session's
	// exact ID: only that session's records and transcript are read, and it is
	// returned alone. When no session has that exact ID (or it is excluded by
	// IncludeLive/LiveOnly/ParkedOnly), Scan falls back to the normal
	// substring scan so hex-prefix and folder-substring filters keep working.
	ExactID bool
}

// DefaultLimit is how many sessions `forgectl resume` shows when unbounded.
// Large enough to cover a few days of work, small enough that the transcript
// reads behind it stay imperceptible.
const DefaultLimit = 25

// historyMeta is the lightweight subset of a ~/.claude/history.jsonl line
// decoded during the full scan; Display is decoded lazily only for the<=Limit
// surviving sessions.
type historyMeta struct {
	Timestamp int64  `json:"timestamp"` // epoch milliseconds
	Project   string `json:"project"`   // the session's cwd
	SessionID string `json:"sessionId"`
}

// historyRecord is the full subset of a ~/.claude/history.jsonl line we read.
type historyRecord struct {
	Display   string `json:"display"`
	Timestamp int64  `json:"timestamp"` // epoch milliseconds
	Project   string `json:"project"`   // the session's cwd
	SessionID string `json:"sessionId"`
}

// Scan merges every source into one newest-first list.
//
// Order matters for cost, not just for precedence: history.jsonl, the live
// registry, parked marks, and per-project transcript filenames are indexed
// first, sorted, and only the candidates needed to fill Limit have their
// transcripts opened.
func Scan(p Paths, opts Opts) ([]Session, error) {
	if opts.Limit <= 0 {
		opts.Limit = DefaultLimit
	}
	if opts.ExactID && validSessionID(opts.Filter) {
		s, ok, err := lookupID(p, opts)
		if err != nil {
			return nil, err
		}
		if ok {
			return []Session{s}, nil
		}
	}

	byID, err := scanHistory(p.historyPath())
	if err != nil {
		return nil, err
	}

	reg := readRegistry(p.registryDir())
	parked := LoadParked(p.StoreDir)
	if len(parked) > 0 {
		for _, e := range reg {
			_ = unmarkResumedFrom(p.StoreDir, parked, e)
		}
	}

	// history.jsonl is the spine, but a session created via /clear can be
	// absent from history.jsonl while existing in the live registry, the
	// parked list, or ~/.claude/projects/<slug>/<id>.jsonl.
	for id, e := range reg {
		if _, ok := byID[id]; !ok {
			byID[id] = &Session{ID: id, Cwd: e.Cwd, LastActive: e.Updated()}
		}
	}
	for id, m := range parked {
		if _, ok := byID[id]; !ok {
			byID[id] = &Session{ID: id, Cwd: m.Cwd, LastActive: m.ParkedAt}
		}
	}

	var idx projectIndex
	if !opts.LiveOnly && !opts.ParkedOnly {
		idx.discover(p, byID)
	}

	sessions := make([]*Session, 0, len(byID))
	for _, s := range byID {
		var regPtr *RegistryEntry
		if e, ok := reg[s.ID]; ok {
			regPtr = &e
		}
		var parkedPtr *ParkedMark
		if m, ok := parked[s.ID]; ok {
			parkedPtr = &m
		}
		if !applySessionSources(s, regPtr, parkedPtr, opts) {
			continue
		}
		sessions = append(sessions, s)
	}

	// Resumable first, then newest first within each group.
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Live != sessions[j].Live {
			return !sessions[i].Live
		}
		if sessions[i].LastActive.Equal(sessions[j].LastActive) {
			return sessions[i].ID < sessions[j].ID
		}
		return sessions[i].LastActive.After(sessions[j].LastActive)
	})

	return collect(p, sessions, opts, &idx), nil
}

// applySessionSources folds registry and parked records onto s and reports
// whether s survives opts' liveness and parked filters. Shared by Scan and
// lookupID so field precedence cannot drift between the two paths.
func applySessionSources(s *Session, reg *RegistryEntry, parked *ParkedMark, opts Opts) bool {
	s.Repo = repoName(s.Cwd)
	if reg != nil {
		s.Version, s.Live = reg.Version, reg.Live
		// A pid is reported only while it is live. A stale <pid>.json
		// left by a crash names a process that is gone (or a reused
		// pid that is someone else's), and `resume ls --json` promises
		// pid absent unless live.
		if reg.Live {
			s.Pid = reg.Pid
		}
		if reg.Cwd != "" {
			s.Cwd, s.Repo = reg.Cwd, repoName(reg.Cwd)
		}
		if u := reg.Updated(); u.After(s.LastActive) {
			s.LastActive = u
		}
		// The registry's name is the /rename name straight from the
		// live process: the highest authority there is.
		if reg.Name != "" {
			s.Name, s.NameSource = reg.Name, NameFromRename
		}
	}
	if parked != nil && !s.Live {
		s.ParkedAt = parked.ParkedAt
		if parked.Cwd != "" {
			s.Cwd, s.Repo = parked.Cwd, repoName(parked.Cwd)
		}
	}
	if !opts.IncludeLive && s.Live {
		return false
	}
	if (opts.LiveOnly && !s.Live) || (opts.ParkedOnly && s.ParkedAt.IsZero()) {
		return false
	}
	return true
}

// lookupID resolves a single session by exact ID without decoding other
// sessions' history lines or transcripts. The caller has already checked
// validSessionID(opts.Filter).
func lookupID(p Paths, opts Opts) (Session, bool, error) {
	id := opts.Filter
	s, err := scanHistoryID(p.historyPath(), id)
	if err != nil {
		return Session{}, false, err
	}
	var regPtr *RegistryEntry
	if e, ok := readRegistryID(p.registryDir(), id); ok {
		regPtr = &e
	}
	var parkedPtr *ParkedMark
	if m, ok := loadParkedMark(p.StoreDir, id); ok {
		if regPtr != nil && regPtr.Live && (regPtr.Pid != m.Pid || regPtr.ProcStart != m.ProcStart) {
			_ = Unmark(p.StoreDir, id)
		} else {
			parkedPtr = &m
		}
	}
	var idx projectIndex
	if s == nil {
		switch {
		case regPtr != nil:
			s = &Session{ID: id, Cwd: regPtr.Cwd, LastActive: regPtr.Updated()}
		case parkedPtr != nil:
			s = &Session{ID: id, Cwd: parkedPtr.Cwd, LastActive: parkedPtr.ParkedAt}
		case !opts.LiveOnly && !opts.ParkedOnly:
			if tp := transcriptPath(p, id, "", &idx); tp != "" {
				if fi, err := os.Stat(tp); err == nil && !fi.IsDir() {
					s = &Session{ID: id, LastActive: fi.ModTime(), fromTranscript: true}
				}
			}
		}
		if s == nil {
			return Session{}, false, nil
		}
	}
	if !applySessionSources(s, regPtr, parkedPtr, opts) {
		return Session{}, false, nil
	}
	enrich(p, s, &idx)
	if s.fromTranscript && s.Cwd == "" {
		return Session{}, false, nil
	}
	return *s, true, nil
}

// collect enriches candidates in order and keeps the ones matching the filter,
// stopping at Limit.
func collect(p Paths, candidates []*Session, opts Opts, idx *projectIndex) []Session {
	out := make([]Session, 0, opts.Limit)
	for _, s := range candidates {
		// When s already holds both a higher-precedence name and cwd, enrich
		// can only populate s.Branch, which Matches never inspects — so a
		// non-matching candidate can be rejected without opening its
		// transcript.
		if opts.Filter != "" && s.Name != "" && s.Cwd != "" && !Matches(*s, opts.Filter) {
			continue
		}
		enrich(p, s, idx)
		if s.fromTranscript && s.Cwd == "" {
			// Skip 0-turn ghost transcript stubs that carry no cwd.
			continue
		}
		if !Matches(*s, opts.Filter) {
			continue
		}
		decodePrompt(s)
		out = append(out, *s)
		if len(out) == opts.Limit {
			break
		}
	}
	return out
}

// decodePrompt lazily extracts LastPrompt from s.rawHistory once s survives
// filtering and the Limit cut.
func decodePrompt(s *Session) {
	if len(s.rawHistory) == 0 {
		return
	}
	var d struct {
		Display string `json:"display"`
	}
	if json.Unmarshal(s.rawHistory, &d) == nil {
		s.LastPrompt = firstLine(workerTask(d.Display))
	}
	s.rawHistory = nil
}

// Matches reports whether a session answers to filter — a case-insensitive
// substring of its repo, name, cwd, or id. An empty filter matches everything.
func Matches(s Session, filter string) bool {
	if filter == "" {
		return true
	}
	f := strings.ToLower(filter)
	for _, field := range []string{s.Repo, s.Name, s.Cwd, s.ID} {
		if strings.Contains(strings.ToLower(field), f) {
			return true
		}
	}
	return false
}

// scanHistory folds history.jsonl into one record per session id, keeping the
// newest raw record and timestamp for each.
func scanHistory(path string) (map[string]*Session, error) {
	f, err := openRegular(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]*Session{}, nil
		}
		return nil, termsafe.Error(err)
	}
	defer func() { _ = f.Close() }()

	byID := map[string]*Session{}
	forEachLineUpTo(f, historyLineMax, func(line []byte) bool {
		var rec historyMeta
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		if !validSessionID(rec.SessionID) {
			return false
		}
		ts := time.UnixMilli(rec.Timestamp)
		s, ok := byID[rec.SessionID]
		if !ok {
			byID[rec.SessionID] = &Session{
				ID:         rec.SessionID,
				Cwd:        rec.Project,
				LastActive: ts,
				rawHistory: bytes.Clone(line),
			}
			return false
		}
		if ts.After(s.LastActive) {
			s.LastActive = ts
			s.rawHistory = append(s.rawHistory[:0], line...)
			if rec.Project != "" {
				s.Cwd = rec.Project
			}
		}
		return false
	})
	return byID, nil
}

// scanHistoryID extracts the history record for a single session ID, skipping
// JSON decoding on every line that does not mention id.
func scanHistoryID(path, id string) (*Session, error) {
	f, err := openRegular(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, termsafe.Error(err)
	}
	defer func() { _ = f.Close() }()

	needle := []byte(id)
	var s *Session
	forEachLineUpTo(f, historyLineMax, func(line []byte) bool {
		if !bytes.Contains(line, needle) {
			return false
		}
		var rec historyRecord
		if json.Unmarshal(line, &rec) != nil || rec.SessionID != id {
			return false
		}
		ts := time.UnixMilli(rec.Timestamp)
		if s == nil {
			s = &Session{
				ID: rec.SessionID, Cwd: rec.Project,
				LastPrompt: firstLine(workerTask(rec.Display)), LastActive: ts,
			}
			return false
		}
		if ts.After(s.LastActive) {
			s.LastActive, s.LastPrompt = ts, firstLine(workerTask(rec.Display))
			if rec.Project != "" {
				s.Cwd = rec.Project
			}
		}
		return false
	})
	return s, nil
}

// repoName is the picker's repo column.
func repoName(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Base(cwd)
}

// promptWidth is how much of a prompt the picker can show on one row, in runes.
const promptWidth = 90

// workerTask drops what forgectl puts before a worker's own text in a
// prompt (forgectl#1466): the envelope's opening tag, and in a launch prompt
// the line it sits on and the fixed preamble after it, so the picker shows
// the task rather than the same opening for every worker. Any other prompt
// is returned as it is.
func workerTask(s string) string {
	rest, ok := strings.CutPrefix(s, "<"+worker.EnvelopeElement+" ")
	if !ok {
		return s
	}
	_, rest, ok = strings.Cut(rest, ">")
	if !ok {
		return s
	}
	after, ok := strings.CutPrefix(rest, "\n")
	if !ok {
		return rest
	}
	for _, p := range worker.LaunchPreambles() {
		if task, ok := strings.CutPrefix(after, p+"\n\n"); ok {
			return task
		}
	}
	return after
}

// firstLine reduces a prompt to a single truncated line, clipping by rune.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > promptWidth {
		return strings.TrimSpace(string(r[:promptWidth])) + "…"
	}
	return strings.Clone(s)
}

// enrich fills in what only the transcript and the per-repo lane file know:
// cwd (for /clear transcripts absent from history.jsonl), git branch, the
// custom-title or ai-title fallback name, and the lane name below it.
func enrich(p Paths, s *Session, idx *projectIndex) {
	if s.enriched {
		return
	}
	s.enriched = true
	needCwd := s.Cwd == ""
	needBranch := s.Branch == ""
	needTitle := s.Name == ""
	if needCwd || needBranch || needTitle {
		meta := readTranscriptMeta(p, s.ID, s.Cwd, idx, needCwd, needBranch, needTitle)
		if needCwd && meta.cwd != "" {
			s.Cwd = meta.cwd
			s.Repo = repoName(s.Cwd)
		}
		if needBranch {
			s.Branch = meta.branch
		}
		if needTitle && meta.title != "" {
			s.Name, s.NameSource = meta.title, meta.titleSource
		}
		if s.fromTranscript && s.Version == "" && meta.version != "" {
			s.Version = meta.version
		}
	}
	if s.Name == "" {
		if lane := readLaneName(s.Cwd, s.ID); lane != "" {
			s.Name, s.NameSource = lane, NameFromLane
		}
	}
}

// transcriptRecord is the subset of a transcript line we read.
type transcriptRecord struct {
	Type        string `json:"type"`
	Cwd         string `json:"cwd"`
	Version     string `json:"version"`
	GitBranch   string `json:"gitBranch"`
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
}

type transcriptMeta struct {
	cwd         string
	version     string
	branch      string
	title       string
	titleSource string
}

const (
	transcriptBufSize  = 64 << 10  // 64 KiB
	transcriptTailSize = 256 << 10 // 256 KiB
	transcriptHeadSize = 256 << 10 // 256 KiB
	historyLineMax     = 32 << 20  // 32 MiB
)

// forEachLine calls fn for every line in r that fits the read buffer, skipping
// any longer one and continuing.
func forEachLine(r io.Reader, fn func(line []byte) (stop bool)) {
	br := bufio.NewReaderSize(r, transcriptBufSize)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			if err != nil {
				return
			}
			continue
		}
		if len(line) > 0 && fn(line) {
			return
		}
		if err != nil {
			return
		}
	}
}

// forEachLineUpTo joins a line's pieces and calls fn when the whole line, its
// '\n' included, is at most limit bytes, skipping (and draining) any longer one.
func forEachLineUpTo(r io.Reader, limit int, fn func(line []byte) (stop bool)) {
	br := bufio.NewReaderSize(r, transcriptBufSize)
	var long []byte
	skipping := false
	for {
		piece, err := br.ReadSlice('\n')
		if len(long) == 0 && !skipping && !errors.Is(err, bufio.ErrBufferFull) {
			if len(piece) > 0 && len(piece) <= limit && fn(piece) {
				return
			}
			if err != nil {
				return
			}
			continue
		}
		if !skipping {
			long = append(long, piece...)
			skipping = len(long) > limit
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if !skipping && len(long) > 0 && fn(long) {
			return
		}
		long, skipping = long[:0], false
		if err != nil {
			return
		}
	}
}

// readTranscript pulls the current git branch and the transcript title
// (custom-title over ai-title) out of a session's transcript.
func readTranscript(p Paths, id, cwd string, idx *projectIndex) (branch, title string) {
	branch, title, _ = readTranscriptNeeds(p, id, cwd, idx, true, true)
	return branch, title
}

func readTranscriptNeeds(p Paths, id, cwd string, idx *projectIndex, needBranch, needTitle bool) (branch, title, titleSource string) {
	m := readTranscriptMeta(p, id, cwd, idx, false, needBranch, needTitle)
	return m.branch, m.title, m.titleSource
}

func readTranscriptMeta(p Paths, id, cwd string, idx *projectIndex, needCwd, needBranch, needTitle bool) transcriptMeta {
	if !needCwd && !needBranch && !needTitle {
		return transcriptMeta{}
	}
	path := transcriptPath(p, id, cwd, idx)
	if path == "" {
		return transcriptMeta{}
	}
	f, err := openRegular(path)
	if err != nil {
		return transcriptMeta{}
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return transcriptMeta{}
	}
	size := fi.Size()
	off := max(size-transcriptTailSize, 0)
	meta := tailTranscript(f, off, needCwd, needBranch, needTitle)

	scanCwd := needCwd && meta.cwd == "" && off > 0
	scanBranch := needBranch && meta.branch == "" && off > 0
	scanTitle := needTitle && meta.title == "" && off > 0
	if !scanCwd && !scanBranch && !scanTitle {
		return meta
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return meta
	}

	headBytes := min(off, int64(transcriptHeadSize))
	var headCustom, headAI string
	forEachLine(io.LimitReader(f, headBytes), func(line []byte) bool {
		hasCwd := scanCwd && bytes.Contains(line, []byte(`"cwd"`))
		hasBranch := scanBranch && bytes.Contains(line, []byte(`"gitBranch"`))
		hasCustom := scanTitle && bytes.Contains(line, []byte(`"custom-title"`))
		hasAI := scanTitle && headCustom == "" && bytes.Contains(line, []byte(`"ai-title"`))
		if !hasCwd && !hasBranch && !hasCustom && !hasAI {
			return false
		}
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		if hasCwd && rec.Cwd != "" {
			meta.cwd = rec.Cwd
			if meta.version == "" && rec.Version != "" {
				meta.version = rec.Version
			}
		}
		if hasBranch && rec.GitBranch != "" {
			meta.branch = rec.GitBranch
		}
		if hasCustom && rec.Type == "custom-title" && rec.CustomTitle != "" {
			headCustom = rec.CustomTitle
		}
		if hasAI && rec.Type == "ai-title" && rec.AITitle != "" {
			headAI = rec.AITitle
		}
		return false
	})
	if scanTitle {
		switch {
		case headCustom != "":
			meta.title, meta.titleSource = headCustom, NameFromCustomTitle
		case headAI != "":
			meta.title, meta.titleSource = headAI, NameFromAITitle
		}
	}
	return meta
}

// tailTranscript scans from off to EOF in one pass for the latest cwd,
// version, gitBranch, and latest title (custom-title outranking ai-title).
func tailTranscript(f *os.File, off int64, needCwd, needBranch, needTitle bool) transcriptMeta {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return transcriptMeta{}
	}
	r := bufio.NewReaderSize(f, transcriptBufSize)
	if off > 0 {
		for {
			_, err := r.ReadSlice('\n')
			if err == nil {
				break
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return transcriptMeta{}
			}
		}
	}
	var meta transcriptMeta
	var customTitle, aiTitle string
	forEachLine(r, func(line []byte) bool {
		hasCwd := needCwd && bytes.Contains(line, []byte(`"cwd"`))
		hasBranch := needBranch && bytes.Contains(line, []byte(`"gitBranch"`))
		hasCustom := needTitle && bytes.Contains(line, []byte(`"custom-title"`))
		hasAI := needTitle && customTitle == "" && bytes.Contains(line, []byte(`"ai-title"`))
		if !hasCwd && !hasBranch && !hasCustom && !hasAI {
			return false
		}
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		if hasCwd && rec.Cwd != "" {
			meta.cwd = rec.Cwd
		}
		if needCwd && rec.Version != "" {
			meta.version = rec.Version
		}
		if hasBranch && rec.GitBranch != "" {
			meta.branch = rec.GitBranch
		}
		if hasCustom && rec.Type == "custom-title" && rec.CustomTitle != "" {
			customTitle = rec.CustomTitle
		}
		if hasAI && rec.Type == "ai-title" && rec.AITitle != "" {
			aiTitle = rec.AITitle
		}
		return false
	})
	switch {
	case customTitle != "":
		meta.title, meta.titleSource = customTitle, NameFromCustomTitle
	case aiTitle != "":
		meta.title, meta.titleSource = aiTitle, NameFromAITitle
	}
	return meta
}

// transcriptPath locates <projects>/<slug>/<id>.jsonl, falling back to
// searching project dirs by filename when the cwd is empty or moved.
func transcriptPath(p Paths, id, cwd string, idx *projectIndex) string {
	if id == "" {
		return ""
	}
	name := id + ".jsonl"
	if cwd != "" {
		guess := filepath.Join(p.projectsDir(), claudeproject.Slug(cwd), name)
		if _, err := os.Stat(guess); err == nil {
			return guess
		}
	}
	if idx != nil {
		return idx.find(p, name)
	}
	dirs, err := idx.list(p)
	if err != nil {
		return ""
	}
	for _, d := range dirs {
		candidate := filepath.Join(p.projectsDir(), d, name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

// projectIndex holds one read of ~/.claude/projects for a whole batch of
// transcript lookups and /clear session discovery.
type projectIndex struct {
	loaded      bool
	dirs        []string
	err         error
	filesLoaded bool
	files       map[string]string
}

// discover indexes every top-level <id>.jsonl across ~/.claude/projects and
// inserts any valid session id absent from byID (such as exited /clear
// sessions that never wrote a history.jsonl prompt) using the transcript's
// modification time. Sessions already present in byID skip Stat/Info syscalls.
func (i *projectIndex) discover(p Paths, byID map[string]*Session) {
	if i == nil {
		return
	}
	i.filesLoaded = true
	dirs, err := i.list(p)
	if err != nil {
		return
	}
	files := make(map[string]string, len(dirs)*4)
	root := p.projectsDir()
	for _, d := range dirs {
		dirPath := filepath.Join(root, d)
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			name := e.Name()
			id := strings.TrimSuffix(name, ".jsonl")
			full := filepath.Join(dirPath, name)

			var symlinkInfo fs.FileInfo
			if e.Type()&fs.ModeSymlink != 0 {
				fi, err := os.Stat(full)
				if err != nil || fi.IsDir() {
					continue
				}
				symlinkInfo = fi
			}
			if _, seen := files[name]; !seen {
				files[name] = full
			}
			if !validSessionID(id) {
				continue
			}
			if prev, exists := byID[id]; exists && !prev.fromTranscript {
				continue
			}
			fi := symlinkInfo
			if fi == nil {
				var err error
				fi, err = e.Info()
				if err != nil || fi.IsDir() {
					continue
				}
			}
			if prev, exists := byID[id]; exists {
				if fi.ModTime().After(prev.LastActive) {
					prev.LastActive = fi.ModTime()
					files[name] = full
				}
				continue
			}
			byID[id] = &Session{
				ID:             id,
				LastActive:     fi.ModTime(),
				fromTranscript: true,
			}
		}
	}
	i.files = files
}

// find returns the full path to <id>.jsonl across every directory under
// ~/.claude/projects, populating the filename map once on the first lookup.
func (i *projectIndex) find(p Paths, name string) string {
	if i == nil {
		return ""
	}
	if !i.filesLoaded {
		i.filesLoaded = true
		dirs, err := i.list(p)
		if err == nil {
			files := make(map[string]string, len(dirs))
			root := p.projectsDir()
			for _, d := range dirs {
				dirPath := filepath.Join(root, d)
				entries, err := os.ReadDir(dirPath)
				if err != nil {
					continue
				}
				for _, e := range entries {
					if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
						continue
					}
					if _, seen := files[e.Name()]; seen {
						continue
					}
					full := filepath.Join(dirPath, e.Name())
					if e.Type()&fs.ModeSymlink != 0 {
						if fi, err := os.Stat(full); err != nil || fi.IsDir() {
							continue
						}
					}
					files[e.Name()] = full
				}
			}
			i.files = files
		}
	}
	return i.files[name]
}

func (i *projectIndex) list(p Paths) ([]string, error) {
	if i != nil && i.loaded {
		return i.dirs, i.err
	}
	var dirs []string
	entries, err := os.ReadDir(p.projectsDir())
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 && isDir(filepath.Join(p.projectsDir(), e.Name())) {
			dirs = append(dirs, e.Name())
		}
	}
	err = termsafe.Error(err)
	if i != nil {
		i.loaded, i.dirs, i.err = true, dirs, err
	}
	return dirs, err
}

// hasTranscript reports whether Claude Code holds this session's transcript.
func hasTranscript(p Paths, id, cwd string, idx *projectIndex) bool {
	return validSessionID(id) && transcriptPath(p, id, cwd, idx) != ""
}

// validSessionID guards every path built from an id AND every id that reaches
// claude's argv. Session ids are uuid/hex-dash tokens and never start with '-'.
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

// isDir reports whether path exists and is a directory.
func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// laneFile is the per-repo session lane record some tooling writes into
// <repo>/.claude/sessions/. It is the lowest-precedence name source.
type laneFile struct {
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
}

// readLaneName returns the lane name declared for this session inside its own
// repo, if one is there.
func readLaneName(cwd, id string) string {
	if cwd == "" || id == "" {
		return ""
	}
	dir := filepath.Join(cwd, ".claude", "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- a .json under the session's own repo
		if err != nil {
			continue
		}
		var lf laneFile
		if json.Unmarshal(data, &lf) != nil {
			continue
		}
		if lf.SessionID == id && lf.Name != "" {
			return lf.Name
		}
	}
	return ""
}
