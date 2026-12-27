// Package resume reads the session records Claude Code leaves on disk, merges
// them with the snapshots forgectl takes of what Claude Code deletes, and
// hands `forgectl resume` one list: every recent session across every repo,
// newest first, with the cwd needed to resume it and the tasks needed to make
// that resume useful.
//
// Two halves with different root causes, which is why the package is shaped
// this way:
//
//   - Session IDENTITY is already durable. ~/.claude/history.jsonl records
//     every prompt with its sessionId, project (= cwd) and timestamp, and the
//     per-project transcript carries cwd, gitBranch and an ai-title. Neither
//     is pruned. Identity therefore needs a reader (Scan), not a persister.
//   - Session TASKS are not. Claude Code removes the JSON under
//     ~/.claude/tasks/<dir>/ when a session ends, leaving only a
//     .highwatermark to prove they existed. Rescuing them needs a real
//     snapshot (Snapshot) and a write-back (Restore).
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
// own snapshot store, the only thing here we write.
type Paths struct {
	ClaudeHome string
	StoreDir   string
	// NoPrune disables store pruning entirely. It is the operator's kill
	// switch for the one part of this package that DELETES their data, and it
	// lives on Paths rather than being read inside Prune so that this stays
	// the only function in the package that touches the environment — a test
	// building Paths by hand is unaffected by whatever the developer has set.
	NoPrune bool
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
		NoPrune:    os.Getenv(noPruneEnv) != "",
	}, nil
}

func (p Paths) historyPath() string { return filepath.Join(p.ClaudeHome, "history.jsonl") }
func (p Paths) projectsDir() string { return filepath.Join(p.ClaudeHome, "projects") }
func (p Paths) registryDir() string { return filepath.Join(p.ClaudeHome, "sessions") }
func (p Paths) tasksDir() string    { return filepath.Join(p.ClaudeHome, "tasks") }
func (p Paths) teamsDir() string    { return filepath.Join(p.ClaudeHome, "teams") }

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
	TaskDir    string    `json:"task_dir,omitempty"`
	Tasks      []Task    `json:"tasks,omitempty"`
	// ParkedAt is when `resume park` stopped the session; zero when it is not
	// parked or is running again.
	ParkedAt time.Time `json:"parked_at,omitzero"`

	// enriched records that the transcript and lane-file reads already ran,
	// so the widened second pass in Scan does not re-open every transcript it
	// already opened.
	enriched bool
}

// Name sources, in the precedence Scan applies (highest first). The source is
// carried alongside the name so the picker and `resume ls --json` can say
// where a label came from — an ai-title is a guess, a /rename name is not.
const (
	NameFromRename      = "rename"
	NameFromStore       = "store"
	NameFromCustomTitle = "custom-title"
	NameFromAITitle     = "ai-title"
	NameFromLane        = "lane"
)

// Opts tunes a Scan.
type Opts struct {
	// Limit caps how many sessions are returned. Zero or negative means
	// DefaultLimit — a computed limit that reaches 0 yields a full page, not
	// an empty one, so callers deriving it should check. The cut happens
	// BEFORE transcripts are opened, so a thousand-session corpus is not
	// parsed to show ten rows.
	//
	// Ordering is resumable-first, then newest-first WITHIN each group — not
	// newest-first overall. A running session sorts below an older resumable
	// one on purpose; see the sort in Scan.
	Limit int
	// Filter, when non-empty, keeps only sessions whose repo, name, or cwd
	// contains it (case-insensitive). Applied before the limit cut, and over
	// every session whenever the pre-cut pool does not fill Limit.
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

// prefilterFactor bounds how many sessions survive the history pass before
// filtering and the limit cut. Filtering can reject most candidates, so the
// pre-cut pool is deliberately wider than Limit.
const prefilterFactor = 8

// historyRecord is the subset of a ~/.claude/history.jsonl line we read. The
// file is the only global, append-only index of sessions, which makes it the
// spine of the merge: every other source is keyed off the ids found here.
type historyRecord struct {
	Display   string `json:"display"`
	Timestamp int64  `json:"timestamp"` // epoch milliseconds
	Project   string `json:"project"`   // the session's cwd
	SessionID string `json:"sessionId"`
}

// Scan merges every source into one newest-first list.
//
// Order matters for cost, not just for precedence: history.jsonl is read in
// full (it is the only index), then filtered and cut, and only the survivors
// have their transcripts opened. The registry, store, and per-repo lane files
// are small enough to read wholesale.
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
	store := LoadAll(p.StoreDir)
	parked := LoadParked(p.StoreDir)

	// history.jsonl is the spine, but it is not the whole skeleton: a
	// session's prompts are recorded against the id in force when they were
	// typed, so a session that arrived through /clear can be live, real, and
	// entirely absent from history (measured — every currently-running
	// session on this machine was). Every other source therefore contributes
	// ids of their own rather than only decorating history's.
	for id, snap := range store {
		if _, ok := byID[id]; ok {
			continue
		}
		byID[id] = &Session{ID: id, Cwd: snap.Cwd, LastActive: snap.LastSeen}
	}
	for id, e := range reg {
		if _, ok := byID[id]; ok {
			continue
		}
		byID[id] = &Session{ID: id, Cwd: e.Cwd, LastActive: e.Updated()}
	}
	for id, m := range parked {
		if _, ok := byID[id]; !ok {
			byID[id] = &Session{ID: id, Cwd: m.Cwd, LastActive: m.ParkedAt}
		}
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
		if !applySessionSources(s, store[s.ID], regPtr, parkedPtr, opts) {
			continue
		}
		sessions = append(sessions, s)
	}

	// Resumable first, then newest first within each group.
	//
	// Recency alone put the wrong rows on top. The sessions you were most
	// recently in are usually the ones still running, and a running session
	// cannot be continued — so a purely chronological list led with entries
	// that answer a selection by refusing it (measured: four of the top six).
	// Live rows still belong in the list, because --fork makes them actionable
	// and dropping one would turn "that session is running" into a silent "no
	// session matched" — they just do not belong above everything you can
	// actually resume.
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Live != sessions[j].Live {
			return !sessions[i].Live
		}
		if sessions[i].LastActive.Equal(sessions[j].LastActive) {
			return sessions[i].ID < sessions[j].ID
		}
		return sessions[i].LastActive.After(sessions[j].LastActive)
	})

	// Pre-cut to a pool wider than Limit: enrichment supplies the ai-title
	// and lane name, which Matches then filters on, so cutting to exactly
	// Limit here would hide matches whose only searchable text has not been
	// read yet.
	pool := opts.Limit
	if opts.Filter != "" {
		pool = opts.Limit * prefilterFactor
	}
	if pool > len(sessions) {
		pool = len(sessions)
	}

	var idx projectIndex
	out := collect(p, sessions[:pool], opts, &idx)

	// A bounded search that comes back short is not the same as nothing
	// more being there. When the pool does not fill the page, a match past it
	// is missing, not absent: an empty pool read as "no session matched", and
	// a pool holding one match of several read as an unambiguous hit that
	// `forgectl resume` execs straight into without the picker (#1706). So
	// widen to everything whenever the pool comes back short. Sessions the
	// pool already enriched are not read again.
	if len(out) < opts.Limit && opts.Filter != "" && pool < len(sessions) {
		out = collect(p, sessions, opts, &idx)
	}
	return out, nil
}

// applySessionSources folds store, registry, and parked records onto s and
// reports whether s survives opts' liveness and parked filters. Shared by Scan
// and lookupID so field precedence cannot drift between the two paths.
func applySessionSources(s *Session, snap *Record, reg *RegistryEntry, parked *ParkedMark, opts Opts) bool {
	s.Repo = repoName(s.Cwd)
	if snap != nil {
		s.Tasks = snap.Tasks
		s.TaskDir = snap.TaskDir
		if s.Cwd == "" {
			s.Cwd = snap.Cwd
		}
		// A snapshot is written at every turn end, so LastSeen can be
		// newer than the last recorded prompt — and once the registry
		// entry is pruned at process exit it may be the only surviving
		// activity signal. Widening here (not just when the id is new)
		// keeps a session from sorting below its true recency, or
		// falling out of the limit cut altogether.
		if snap.LastSeen.After(s.LastActive) {
			s.LastActive = snap.LastSeen
		}
		if snap.Name != "" {
			s.Name, s.NameSource = snap.Name, NameFromStore
		}
		if snap.Version != "" {
			s.Version = snap.Version
		}
		if snap.Branch != "" {
			s.Branch = snap.Branch
		}
	}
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
		// The registry reports activity a prompt does not: a session
		// working through a long turn has a fresh updatedAt and a
		// stale last prompt, and "when was I last in this" is what
		// the ordering answers.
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
		// Where the parked process ran, which history can disagree with.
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
// sessions' history lines, store files, or transcripts. The caller has already
// checked validSessionID(opts.Filter).
func lookupID(p Paths, opts Opts) (Session, bool, error) {
	id := opts.Filter
	s, err := scanHistoryID(p.historyPath(), id)
	if err != nil {
		return Session{}, false, err
	}
	var snapPtr *Record
	if snap, ok := Load(p.StoreDir, id); ok {
		snapPtr = snap
	}
	var regPtr *RegistryEntry
	if e, ok := readRegistryID(p.registryDir(), id); ok {
		regPtr = &e
	}
	var parkedPtr *ParkedMark
	if m, ok := loadParkedMark(p.StoreDir, id); ok {
		parkedPtr = &m
	}
	if s == nil {
		switch {
		case snapPtr != nil:
			s = &Session{ID: id, Cwd: snapPtr.Cwd, LastActive: snapPtr.LastSeen}
		case regPtr != nil:
			s = &Session{ID: id, Cwd: regPtr.Cwd, LastActive: regPtr.Updated()}
		case parkedPtr != nil:
			s = &Session{ID: id, Cwd: parkedPtr.Cwd, LastActive: parkedPtr.ParkedAt}
		default:
			return Session{}, false, nil
		}
	}
	if !applySessionSources(s, snapPtr, regPtr, parkedPtr, opts) {
		return Session{}, false, nil
	}
	enrich(p, s, nil)
	return *s, true, nil
}

// collect enriches candidates in order and keeps the ones matching the filter,
// stopping at Limit.
func collect(p Paths, candidates []*Session, opts Opts, idx *projectIndex) []Session {
	out := make([]Session, 0, opts.Limit)
	for _, s := range candidates {
		// When s already holds a higher-precedence name (rename or store),
		// enrich can only populate s.Branch, which Matches never inspects —
		// so a non-matching candidate can be rejected without opening its
		// transcript.
		if opts.Filter != "" && s.Name != "" && !Matches(*s, opts.Filter) {
			continue
		}
		enrich(p, s, idx)
		if !Matches(*s, opts.Filter) {
			continue
		}
		out = append(out, *s)
		if len(out) == opts.Limit {
			break
		}
	}
	return out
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
// newest prompt and timestamp for each.
//
// It reads line by line, skipping a corrupt record, and keeps lines up to
// historyLineMax whole: a history entry embeds pasted content verbatim, so
// single lines run to megabytes and each is a session.
func scanHistory(path string) (map[string]*Session, error) {
	f, err := openRegular(path)
	if err != nil {
		// No history is an empty list, not a failure: a fresh machine has
		// nothing to resume and should say so calmly.
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]*Session{}, nil
		}
		return nil, termsafe.Error(err)
	}
	defer func() { _ = f.Close() }()

	byID := map[string]*Session{}
	// Line-wise with a skip, NOT a json.Decoder stream. A Decoder does not
	// resynchronize at line boundaries, so one corrupt record anywhere ends
	// the whole read — and since history.jsonl is append-only, what that
	// silently discards is everything AFTER the bad line: the newest
	// sessions, which are exactly the ones the picker exists to show.
	// Unlike a transcript, the fields we want are ON the long lines (a
	// pasted prompt is the record), so the cap is a sanity bound, not the
	// transcript's 64 KiB skip.
	forEachLineUpTo(f, historyLineMax, func(line []byte) bool {
		var rec historyRecord
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		// Validate at the point of ADMISSION. Ids from this file flow on
		// into filepath.Join (transcript lookup, task dirs) and into
		// claude's argv, and guarding each of those sinks separately is how
		// one gets missed — transcriptPath was exactly that miss.
		if !validSessionID(rec.SessionID) {
			return false
		}
		ts := time.UnixMilli(rec.Timestamp)
		s, ok := byID[rec.SessionID]
		if !ok {
			byID[rec.SessionID] = &Session{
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

// repoName is the picker's repo column. filepath.Base is not enough on its
// own: it answers "." for an empty path, and a session recovered from a store
// record with no cwd would show a bare dot where a repo name belongs.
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

// firstLine reduces a prompt to a single truncated line. Prompts are
// multi-line and carry pasted blocks; the picker has one row.
//
// The clip is by RUNE, not byte. A byte slice through a multi-byte character
// leaves invalid UTF-8, which json.Marshal then silently rewrites to U+FFFD —
// a mangled prompt in --json output with nothing to indicate why.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > promptWidth {
		return strings.TrimSpace(string(r[:promptWidth])) + "…"
	}
	// A copy, not a substring: s can be the first line of a pasted prompt
	// megabytes long, and a substring would keep all of it alive for as long
	// as the session row lives.
	return strings.Clone(s)
}

// enrich fills in what only the transcript and the per-repo lane file know:
// the git branch, the custom-title or ai-title fallback name, and the lane
// name below it. Both reads are best-effort — a session with neither is still
// resumable.
func enrich(p Paths, s *Session, idx *projectIndex) {
	if s.enriched {
		return
	}
	s.enriched = true
	needBranch := s.Branch == ""
	needTitle := s.Name == ""
	if needBranch || needTitle {
		branch, title, titleSource := readTranscriptNeeds(p, s.ID, s.Cwd, idx, needBranch, needTitle)
		if needBranch {
			s.Branch = branch
		}
		if needTitle && title != "" {
			s.Name, s.NameSource = title, titleSource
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
	GitBranch   string `json:"gitBranch"`
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
}

// transcriptBufSize is the read buffer for a transcript line (and the piece
// size forEachLineUpTo reads history in). Transcript lines embed whole message
// bodies and pasted blocks, so some run far past this; a longer transcript
// line is skipped (see forEachLine) rather than buffered, since neither field
// we want lives on one.
const transcriptBufSize = 64 << 10 // 64 KiB

// transcriptTailSize is how much of a transcript's end readTranscriptNeeds
// reads for the current git branch and latest custom-title or ai-title. Every
// user and assistant record carries gitBranch, renamed sessions emit
// custom-title on every turn, and Claude Code re-emits ai-title near EOF.
const transcriptTailSize = 256 << 10 // 256 KiB

// transcriptHeadSize bounds the fallback read from byte 0 when the tail window
// lacked a title or branch on a transcript larger than transcriptTailSize.
// Over half of large transcripts carry no ai-title anywhere, so an unbounded
// forward scan would stream gigabytes of middle turns to find nothing.
const transcriptHeadSize = 256 << 10 // 256 KiB

// historyLineMax bounds one history.jsonl line. A history record carries its
// pasted prompt inline, so lines run to megabytes and each one is a session we
// must not drop. The bound caps how much of one line is buffered: a longer
// line is still read through (drained) but never held, so a corrupt file
// cannot grow the buffer without limit. Decoding a line just under the bound
// briefly needs a few times its size.
const historyLineMax = 32 << 20 // 32 MiB

// forEachLine calls fn for every line in r that fits the read buffer, skipping
// any longer one and continuing.
//
// It uses bufio.Reader rather than bufio.Scanner deliberately. A Scanner with a
// size cap does NOT skip an over-long token — it fails with ErrTooLong and stops
// UNRECOVERABLY, returning false from every later Scan with the underlying
// reader advanced an arbitrary distance. Against transcripts, where one pasted
// blob can dwarf every other line, that turns a bound that reads like a safety
// limit into a silent truncation point: the fields we want sit on ordinary short
// records, and a single huge line early on would cost us all of them.
func forEachLine(r io.Reader, fn func(line []byte) (stop bool)) {
	br := bufio.NewReaderSize(r, transcriptBufSize)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// Over-long line: drain to its newline and move on.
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

// forEachLineUpTo is forEachLine for lines longer than the read buffer: it
// joins a line's pieces and calls fn when the whole line, its '\n' included,
// is at most limit bytes, skipping (and draining) any longer one. The slice fn
// gets is reused for the next line, so fn must copy anything it keeps.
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
			continue // the line goes on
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
//
// It reads the final transcriptTailSize bytes first for both fields — where the
// latest gitBranch, re-emitted custom-title, and re-emitted ai-title sit — and
// falls back to a bounded transcriptHeadSize head read only when a large
// transcript's tail lacked one of them, never streaming multi-megabyte middle
// turns when a session has no ai-title at all.
func readTranscript(p Paths, id, cwd string, idx *projectIndex) (branch, title string) {
	branch, title, _ = readTranscriptNeeds(p, id, cwd, idx, true, true)
	return branch, title
}

func readTranscriptNeeds(p Paths, id, cwd string, idx *projectIndex, needBranch, needTitle bool) (branch, title, titleSource string) {
	if !needBranch && !needTitle {
		return "", "", ""
	}
	path := transcriptPath(p, id, cwd, idx)
	if path == "" {
		return "", "", ""
	}
	f, err := openRegular(path)
	if err != nil {
		return "", "", ""
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return "", "", ""
	}
	size := fi.Size()
	off := max(size-transcriptTailSize, 0)
	branch, title, titleSource = tailTranscript(f, off, needBranch, needTitle)

	// When the tail already started at byte 0, nothing earlier exists.
	// Otherwise fall back to a bounded read of the head (never past off or
	// transcriptHeadSize) so an early-only ai-title or gitBranch still
	// resolves without streaming gigabytes of middle turns.
	scanBranch := needBranch && branch == "" && off > 0
	scanTitle := needTitle && title == "" && off > 0
	if !scanBranch && !scanTitle {
		return branch, title, titleSource
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return branch, title, titleSource
	}

	headBytes := min(off, int64(transcriptHeadSize))
	var headCustom, headAI string
	forEachLine(io.LimitReader(f, headBytes), func(line []byte) bool {
		hasBranch := scanBranch && bytes.Contains(line, []byte(`"gitBranch"`))
		hasCustom := scanTitle && bytes.Contains(line, []byte(`"custom-title"`))
		hasAI := scanTitle && headCustom == "" && bytes.Contains(line, []byte(`"ai-title"`))
		if !hasBranch && !hasCustom && !hasAI {
			return false
		}
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		if hasBranch && rec.GitBranch != "" {
			branch = rec.GitBranch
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
			title, titleSource = headCustom, NameFromCustomTitle
		case headAI != "":
			title, titleSource = headAI, NameFromAITitle
		}
	}
	return branch, title, titleSource
}

// tailTranscript scans from off to EOF in one pass for the latest gitBranch
// and latest title (custom-title outranking ai-title). A read that starts
// mid-file drops the partial line it lands in.
func tailTranscript(f *os.File, off int64, needBranch, needTitle bool) (branch, title, titleSource string) {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", "", ""
	}
	r := bufio.NewReaderSize(f, transcriptBufSize)
	if off > 0 {
		// Drain the partial line the read began in, however long it is.
		for {
			_, err := r.ReadSlice('\n')
			if err == nil {
				break
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return "", "", ""
			}
		}
	}
	var customTitle, aiTitle string
	forEachLine(r, func(line []byte) bool {
		hasBranch := needBranch && bytes.Contains(line, []byte(`"gitBranch"`))
		hasCustom := needTitle && bytes.Contains(line, []byte(`"custom-title"`))
		hasAI := needTitle && customTitle == "" && bytes.Contains(line, []byte(`"ai-title"`))
		if !hasBranch && !hasCustom && !hasAI {
			return false
		}
		var rec transcriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		if hasBranch && rec.GitBranch != "" {
			branch = rec.GitBranch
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
		return branch, customTitle, NameFromCustomTitle
	case aiTitle != "":
		return branch, aiTitle, NameFromAITitle
	default:
		return branch, "", ""
	}
}

// transcriptPath locates <projects>/<slug>/<id>.jsonl. The slug is the cwd
// with every non-alphanumeric byte replaced by '-', but that encoding is
// Claude Code's, not ours — so a miss falls back to searching the project
// dirs by filename rather than trusting the derivation.
//
// idx may be nil, which reads the project directory fresh on every miss. A
// caller resolving many ids in one pass should hand one in: the fallback is
// where the cost is, and a batch is mostly fallbacks by the time it matters.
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
