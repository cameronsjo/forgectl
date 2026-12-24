package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// Stage is how far a worker launch got. A launch writes StagePending before it
// creates anything and moves forward after each step, so a launch that dies
// partway leaves a row naming what it made.
type Stage string

const (
	// StagePending: the row exists, nothing else does yet.
	StagePending Stage = "pending"
	// StageWorktree: the worktree exists; no workspace has been started.
	StageWorktree Stage = "worktree"
	// StageLaunched: the harness started and the row carries its Ref.
	StageLaunched Stage = "launched"
	// StageFailed: a step failed. Worktree and Recovery say what may remain.
	StageFailed Stage = "failed"
	// StageClosed: `surface close` closed the workspace and kept the
	// worktree, because a removal check failed. A later close retries it.
	StageClosed Stage = "closed"
)

// Row is one worker in the ledger.
type Row struct {
	Name      string    `json:"name"`
	Harness   string    `json:"harness,omitempty"`
	Branch    string    `json:"branch"`
	Worktree  string    `json:"worktree,omitempty"`
	Base      string    `json:"base,omitempty"`
	Stage     Stage     `json:"stage"`
	StartedAt time.Time `json:"started_at"`
	// Ref is the encoded backend.Ref of the worker's workspace. It is kept
	// encoded here and decoded with backend.DecodeRef by whoever acts on it,
	// so this package never holds an unvalidated reference.
	Ref json.RawMessage `json:"ref,omitempty"`
	// Recovery is the ownership tag of a workspace a failed launch could not
	// close, when there is one.
	Recovery string `json:"recovery,omitempty"`
	// Failure is the error a failed step reported.
	Failure string `json:"failure,omitempty"`
	// Brief is the last brief recorded for the worker, or nil before one.
	// It is written before the brief is sent, so a send that dies partway
	// still leaves the marker its report will carry.
	Brief *Brief `json:"brief,omitempty"`
	// SessionID is the --session-id a claude worker was started with, and
	// Transcript the file Claude Code writes that session to. Both are empty
	// for a codex worker.
	SessionID  string `json:"session_id,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	// LaunchID is the claim of the removed work queue a row was launched
	// for. Nothing writes it now; it is kept so an old row is rewritten
	// whole.
	LaunchID string `json:"launch_id,omitempty"`
	// BranchFrom is where the worktree's branch came from: BranchNew,
	// BranchLocal or BranchOrigin. It is written with the worktree; a row
	// from before the field existed has none.
	BranchFrom string `json:"branch_from,omitempty"`
	// GitHubRepo and GitHubRepoID are the repository's canonical
	// nameWithOwner and numeric id, read from GitHub when the launch began
	// (merge.IdentityQuery). Both are empty for a repository whose origin is
	// not on github.com. surface status and surface close read these, never the checkout's
	// .git/config, which a worker can rewrite.
	GitHubRepo   string `json:"github_repo,omitempty"`
	GitHubRepoID int64  `json:"github_repo_id,omitempty"`
	// ClosedAt is when a close first marked the row StageClosed (it kept
	// the worktree). `surface prune` ages a closed row by it. A row closed
	// before the field existed has none.
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	// Posture is the worker's resolved posture as the launch built it: each
	// field its harness takes (permission_mode for claude, the sandbox and
	// approval policy for codex), its value, and where the value came from
	// (default, launch.worker, repo-profile or launcher). It is written with
	// the harness, before the worker starts; a row from before the field
	// existed has none.
	Posture []PostureSetting `json:"posture,omitempty"`
	// HcSelection is an hc worker's core selection digest
	// (hcadapter.Adapter.SelectionDigest), written by Begin. `surface forget`
	// calls a changed core id a wiped core only when the digest is the same
	// now. Empty for a herdr worker and for a row from before the field.
	HcSelection string `json:"hc_selection,omitempty"`
	// ReadOnly marks a worker launched with --read-only: it runs in the
	// repository's own checkout, so it has no branch and no worktree, and
	// one found under its name is not its own. Begin writes it.
	ReadOnly bool `json:"read_only,omitempty"`
	// HcSocket is the socket the worker's hc core listened on when the launch
	// finished (hcadapter.ListeningSocket). The worker verbs check it before
	// they run hc, which would start a core when none runs. Empty when no
	// socket was found and for a row from before the field.
	HcSocket string `json:"hc_socket,omitempty"`
}

// PostureSetting is one resolved worker posture field and its source.
type PostureSetting struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// ledgerVersion is the on-disk format version. A file with another version is
// refused rather than rewritten, so an older build never drops fields a newer
// one wrote.
const ledgerVersion = 1

type ledgerFile struct {
	Version int    `json:"version"`
	Repo    string `json:"repo"`
	Session string `json:"session"`
	Workers []Row  `json:"workers"`
}

var (
	// ErrNameTaken reports a launch whose name already has a row.
	ErrNameTaken = errors.New("worker: a worker with that name is already in this repo's ledger")
	// ErrNoRow reports an update for a name with no row.
	ErrNoRow = errors.New("worker: no ledger row with that name")
	// ErrLedgerUnreadable reports a ledger file that exists but cannot be used.
	ErrLedgerUnreadable = errors.New("worker: the ledger file is unreadable")
)

// maxUnknownFieldLen bounds the unknown field name an error quotes.
const maxUnknownFieldLen = 64

// maxLedgerBytes caps a ledger file. A few hundred workers fit easily; a file
// past this is not one forgectl wrote.
const maxLedgerBytes = 1 << 20

// ledgerKey names the ledger file for a repo and herdr session. It is a hash,
// never the path text, so a repo path cannot shape a file name.
func ledgerKey(repo, session string) string {
	sum := sha256.Sum256([]byte(repo + "\x00" + session))
	return hex.EncodeToString(sum[:16])
}

// decodeLedger parses a ledger file. Empty data is a new ledger. A file whose
// recorded repo or session differs from the one asked for is refused: the key
// is a truncated hash, and acting on another repo's rows is the failure that
// matters.
func decodeLedger(data []byte, repo, session string) (ledgerFile, error) {
	if len(data) == 0 {
		return ledgerFile{Version: ledgerVersion, Repo: repo, Session: session}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f ledgerFile
	if err := dec.Decode(&f); err != nil {
		// Fields are added without a version change, so an unknown one is
		// almost always a newer forgectl's row. Decoding stays strict: a
		// rewrite by this build would drop that field.
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			// The name comes from the file: keep it to one short, escaped line.
			return ledgerFile{}, fmt.Errorf("%w: it holds field %s, which a newer forgectl wrote; upgrade every forgectl on this machine", ErrLedgerUnreadable, termsafe.SafeLineMax(field, maxUnknownFieldLen))
		}
		return ledgerFile{}, fmt.Errorf("%w: %w", ErrLedgerUnreadable, err)
	}
	if f.Version != ledgerVersion {
		return ledgerFile{}, fmt.Errorf("%w: version %d, this build reads %d", ErrLedgerUnreadable, f.Version, ledgerVersion)
	}
	if f.Repo != repo || f.Session != session {
		return ledgerFile{}, fmt.Errorf("%w: it belongs to another repo or session", ErrLedgerUnreadable)
	}
	return f, nil
}

func encodeLedger(f ledgerFile) ([]byte, error) {
	// termsafe:allow-raw-json private 0600 ledger file read back by forgectl, never written to a terminal
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// insertRow adds row, refusing a name that is already present, with one
// exception. A failed launch keeps its row on purpose when it names a
// worktree, a workspace, or a recovery tag, because those may still hold work.
// A failed row that names none of them created nothing, so a retry under the
// same name replaces it.
func insertRow(rows []Row, row Row) ([]Row, error) {
	for i, r := range rows {
		if r.Name != row.Name {
			continue
		}
		if !CreatedNothing(r) {
			return nil, ErrNameTaken
		}
		rows[i] = row
		return rows, nil
	}
	return append(rows, row), nil
}

// CreatedNothing reports whether r is a failed row that names no worktree,
// workspace, or recovery tag: its launch left nothing behind, so a retry under
// the same name may replace it.
func CreatedNothing(r Row) bool {
	return r.Stage == StageFailed && r.Worktree == "" && len(r.Ref) == 0 && r.Recovery == ""
}

// updateRow applies fn to the row named name.
func updateRow(rows []Row, name string, fn func(*Row)) ([]Row, error) {
	for i := range rows {
		if rows[i].Name == name {
			fn(&rows[i])
			return rows, nil
		}
	}
	return nil, ErrNoRow
}

// store is the file the ledger lives in. update holds an exclusive lock for
// the whole read-modify-write.
type store interface {
	read() ([]byte, error)
	update(fn func([]byte) ([]byte, error)) error
	// lockNamed takes an exclusive lock on a lock file of its own, named
	// after the ledger and suffix, waiting until ctx ends. release frees it.
	lockNamed(ctx context.Context, suffix string) (release func(), err error)
}

// ErrBriefBusy reports a brief lock another brief still holds when the
// caller's context ended.
var ErrBriefBusy = errors.New("worker: another brief to this worker is still running")

// LockBrief takes the worker's brief lock, so two briefs to one worker run
// one at a time: an hc brief's Escape spacing reads the last brief's time,
// and two briefs that both read it before either records would both send an
// Escape inside the harness's double-press window. The lock is a file of its
// own beside the ledger, keyed by a hash of the name, so it never holds up
// the ledger's own updates. It waits until ctx ends (ErrBriefBusy), then
// returns the worker's row as it is under the lock. Call release when the
// brief has sent and recorded.
func (l *Ledger) LockBrief(ctx context.Context, name string) (func(), Row, error) {
	sum := sha256.Sum256([]byte(name))
	release, err := l.store.lockNamed(ctx, "brief-"+hex.EncodeToString(sum[:8]))
	if err != nil {
		return nil, Row{}, err
	}
	rows, err := l.Rows()
	if err != nil {
		release()
		return nil, Row{}, err
	}
	for _, r := range rows {
		if r.Name == name {
			return release, r, nil
		}
	}
	release()
	return nil, Row{}, ErrNoRow
}

// Ledger records the workers started for one repo in one herdr session.
type Ledger struct {
	repo    string
	session string
	store   store
}

// Open returns the ledger for repo (an absolute, symlink-resolved repo top)
// and the herdr session name. Ledgers live in $XDG_STATE_HOME/forgectl/surface,
// defaulting to ~/.local/state.
func Open(repo, session string) (*Ledger, error) {
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, err
	}
	return openAt(base, repo, session)
}

func openAt(stateBase, repo, session string) (*Ledger, error) {
	if !filepath.IsAbs(repo) || session == "" {
		return nil, errors.New("worker: a ledger needs an absolute repo path and a session name")
	}
	return &Ledger{
		repo:    repo,
		session: session,
		store:   newFileStore(stateBase, ledgerKey(repo, session)),
	}, nil
}

// Begin writes a new pending row.
func (l *Ledger) Begin(row Row) error {
	row.Stage = StagePending
	return l.mutate(func(rows []Row) ([]Row, error) { return insertRow(rows, row) })
}

// Update changes the row named name.
func (l *Ledger) Update(name string, fn func(*Row)) error {
	return l.mutate(func(rows []Row) ([]Row, error) { return updateRow(rows, name, fn) })
}

// ErrRowChanged reports a conditional change to a row that no longer matches
// what the caller read: a launch reused the name, or the row moved on.
var ErrRowChanged = errors.New("worker: the ledger row changed since it was read")

// SameRow reports whether a row is still the one read as was: the same
// launch (start time) at the same stage. It is the guard close passes to
// RemoveIf and UpdateIf.
func SameRow(was Row) func(Row) bool {
	return func(r Row) bool { return r.StartedAt.Equal(was.StartedAt) && r.Stage == was.Stage }
}

// RemoveIf deletes the row named name when match accepts it.
func (l *Ledger) RemoveIf(name string, match func(Row) bool) error {
	return l.mutate(func(rows []Row) ([]Row, error) {
		for i := range rows {
			if rows[i].Name != name {
				continue
			}
			if !match(rows[i]) {
				return nil, ErrRowChanged
			}
			return append(rows[:i:i], rows[i+1:]...), nil
		}
		return nil, ErrNoRow
	})
}

// UpdateIf changes the row named name when match accepts it.
func (l *Ledger) UpdateIf(name string, match func(Row) bool, fn func(*Row)) error {
	return l.mutate(func(rows []Row) ([]Row, error) {
		for i := range rows {
			if rows[i].Name != name {
				continue
			}
			if !match(rows[i]) {
				return nil, ErrRowChanged
			}
			fn(&rows[i])
			return rows, nil
		}
		return nil, ErrNoRow
	})
}

// NameTaken reports whether Begin would refuse name with ErrNameTaken, without
// writing: a row with that name exists and is not a failed launch that created
// nothing. `surface launch --dry-run` asks it.
func (l *Ledger) NameTaken(name string) (bool, error) {
	rows, err := l.Rows()
	if err != nil {
		return false, err
	}
	_, err = insertRow(slices.Clone(rows), Row{Name: name})
	return errors.Is(err, ErrNameTaken), nil
}

// LedgerID names one ledger: the repo and herdr session it records.
type LedgerID struct {
	Repo    string
	Session string
}

// ListLedgers returns the ledgers in $XDG_STATE_HOME/forgectl/surface, read
// from each ledger file's own repo and session. A file named like a ledger
// that does not parse, or whose name is not its repo and session's key, is
// returned in bad by name, so `surface prune` can say what it skipped.
func ListLedgers() (ids []LedgerID, bad []string, err error) {
	base, err := config.LaunchUsageBase()
	if err != nil {
		return nil, nil, err
	}
	return listLedgersAt(base)
}

// isLedgerFileName reports a name of the form <32 hex>.json.
func isLedgerFileName(name string) bool {
	key, ok := strings.CutSuffix(name, ".json")
	if !ok || len(key) != 32 {
		return false
	}
	for _, r := range key {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// ledgerIDOf reads a ledger file's repo and session and checks the file is
// named by their key.
func ledgerIDOf(name string, data []byte) (LedgerID, error) {
	var head struct {
		Version int    `json:"version"`
		Repo    string `json:"repo"`
		Session string `json:"session"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return LedgerID{}, fmt.Errorf("%w: %w", ErrLedgerUnreadable, err)
	}
	if head.Version != ledgerVersion || !filepath.IsAbs(head.Repo) || head.Session == "" {
		return LedgerID{}, fmt.Errorf("%w: version %d, repo %q, session %q", ErrLedgerUnreadable, head.Version, head.Repo, head.Session)
	}
	if ledgerKey(head.Repo, head.Session)+".json" != name {
		return LedgerID{}, fmt.Errorf("%w: it is not named for its repo and session", ErrLedgerUnreadable)
	}
	return LedgerID{Repo: head.Repo, Session: head.Session}, nil
}

// Rows returns every row.
func (l *Ledger) Rows() ([]Row, error) {
	data, err := l.store.read()
	if err != nil {
		return nil, err
	}
	f, err := decodeLedger(data, l.repo, l.session)
	if err != nil {
		return nil, err
	}
	return f.Workers, nil
}

func (l *Ledger) mutate(fn func([]Row) ([]Row, error)) error {
	return l.store.update(func(data []byte) ([]byte, error) {
		f, err := decodeLedger(data, l.repo, l.session)
		if err != nil {
			return nil, err
		}
		rows, err := fn(f.Workers)
		if err != nil {
			return nil, err
		}
		f.Workers = rows
		return encodeLedger(f)
	})
}
