// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package resume

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cameronsjo/forgectl/internal/claudeproject"
	"github.com/cameronsjo/forgectl/internal/surface/mail"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// `forgectl resume park` stops live sessions that are provably idle and
// records them, so `resume unpark` can bring them back. It uses restart's
// four checks (restart.go) and never waits: a session that fails one is
// reported and left running.

// ParkEnv is every side effect a park run has outside a session's terminal.
type ParkEnv interface {
	ReadEntry(pid int) (RegistryEntry, bool)
	Alive(pid int) bool
	Identity(pid int) (ProcIdentity, error)
	Terminate(pid int) error
	// Capture saves the name and tasks the session's exit would destroy.
	Capture(sessionID string) error
	// IsWorker reports whether forgectl launched the process as a worker.
	IsWorker(pid int) (bool, error)
	// Locate finds the terminal the session runs in.
	Locate(ctx context.Context, s OutdatedSession) (ParkHost, string, error)
}

// ParkHost reads and closes one kind of terminal.
type ParkHost interface {
	Pane(ctx context.Context, pane string) (PaneState, error)
	Screen(ctx context.Context, pane string) (string, error)
	// Close closes a pane whose claude has exited, unless something else runs
	// in it. shellPID is the pane's own program as seen before the stop.
	Close(ctx context.Context, pane string, shellPID int) error
}

// ParkRequest is one `resume park` run. The zero value of every seam field
// means production.
type ParkRequest struct {
	Paths Paths
	// Filters select live sessions as `resume` filters do; Idle, when positive,
	// keeps those with no activity for that long. One of the two is required.
	Filters []string
	Idle    time.Duration
	DryRun  bool
	Env     ParkEnv
	// CheckResume makes the checks a later `forgectl resume` of s will make.
	CheckResume func(s Session) error
	Progress    func(ParkEvent)
	// Options bounds the waits; only StopWait, Tick, Now and Sleep are used.
	Options RestartOptions
	// HandleSignals is RestartRequest.HandleSignals.
	HandleSignals bool

	Ancestors func() map[int]bool
	ReadOnly  func(id string) (bool, error)
}

// ParkState is what became of one session.
type ParkState string

// The states a session can end in. ParkReady is a dry run's "would park".
const (
	ParkReady   ParkState = "park"
	ParkParked  ParkState = "parked"
	ParkSkipped ParkState = "skipped"
	ParkFailed  ParkState = "failed"
	// ParkLeft: a signal ended the run before the session was looked at.
	ParkLeft ParkState = "left"
)

// ParkEvent is one session's outcome.
type ParkEvent struct {
	Session Session
	State   ParkState
	Detail  string
	// Manual is the by-hand resume, set when the session may have been stopped
	// without being recorded.
	Manual string
}

// ErrNoLiveMatch reports a filter that names no running session.
var ErrNoLiveMatch = errors.New("no running session matched")

// subagentQuiet is how long a session's subagent transcripts must have been
// still. The status of a session with a background subagent is not measured,
// so `idle` alone does not rule one out. A subagent writes nothing while a tool
// runs, and Claude Code stops a foreground Bash command after 10 minutes by
// default, so the window is longer than that. Child processes are not used:
// MCP servers are children of an idle claude too.
const subagentQuiet = 15 * time.Minute

// Park selects sessions and parks each in turn. It holds the lock restart
// holds, so the two never act on one session at once.
func Park(ctx context.Context, req ParkRequest) ([]ParkEvent, error) {
	req.fill()
	if len(req.Filters) == 0 && req.Idle <= 0 {
		return nil, errors.New("nothing selects a session to park")
	}
	if !req.DryRun {
		release, err := lockRestart(req.Paths.StoreDir)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	selected, err := req.selectSessions()
	if err != nil {
		return nil, err
	}
	if req.HandleSignals && !req.DryRun {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		signal.Ignore(syscall.SIGPIPE)
		defer signal.Reset(syscall.SIGPIPE)
	}
	ancestors := req.Ancestors()
	events := make([]ParkEvent, 0, len(selected))
	for _, s := range selected {
		ev := ParkEvent{Session: s, State: ParkLeft, Detail: "the run was cancelled before it was checked; still running"}
		if ctx.Err() == nil {
			ev = req.parkOne(ctx, s, ancestors)
		}
		req.Progress(ev)
		events = append(events, ev)
	}
	return events, nil
}

func (r *ParkRequest) fill() {
	r.Options.fill()
	if r.Progress == nil {
		r.Progress = func(ParkEvent) {}
	}
	if r.Ancestors == nil {
		r.Ancestors = AncestorPids
	}
	if r.ReadOnly == nil {
		r.ReadOnly = worker.IsReadOnlySession
	}
	if r.CheckResume == nil {
		r.CheckResume = func(Session) error { return nil }
	}
}

// selectSessions returns the running sessions the filters and Idle pick.
func (r *ParkRequest) selectSessions() ([]Session, error) {
	live, err := Scan(r.Paths, Opts{IncludeLive: true, LiveOnly: true, Limit: max(len(LiveEntries(r.Paths)), 1)})
	if err != nil {
		return nil, err
	}
	picked, err := MatchAll(live, r.Filters)
	if err != nil {
		return nil, fmt.Errorf("%w %w", ErrNoLiveMatch, err)
	}
	if r.Idle <= 0 {
		return picked, nil
	}
	return slices.DeleteFunc(picked, func(s Session) bool {
		return r.Options.Now().Sub(r.lastActivity(s)) < r.Idle
	}), nil
}

// MatchAll returns the sessions any filter matches, each once, in list order;
// no filter matches all of them. A filter that is a whole id matches that
// session alone, since another session's folder can hold the id. A filter
// that matches nothing is an error quoting it.
func MatchAll(sessions []Session, filters []string) ([]Session, error) {
	if len(filters) == 0 {
		return sessions, nil
	}
	want := map[string]bool{}
	for _, f := range filters {
		hit := false
		exact := slices.ContainsFunc(sessions, func(s Session) bool { return s.ID == f })
		for _, s := range sessions {
			if (exact && s.ID == f) || (!exact && Matches(s, f)) {
				want[s.ID], hit = true, true
			}
		}
		if !hit {
			return nil, errors.New(termsafe.SafeLineMax(fmt.Sprintf("%q", f), detailLimit))
		}
	}
	var out []Session
	for _, s := range sessions {
		if want[s.ID] {
			out = append(out, s)
		}
	}
	return out, nil
}

// lastActivity is the newest sign of work in a session. Not s.LastActive:
// a snapshot stamps every live session, so any session's turn moves it.
func (r *ParkRequest) lastActivity(s Session) time.Time {
	var last time.Time
	if e, ok := r.Env.ReadEntry(s.Pid); ok {
		last = e.Updated()
	}
	path := transcriptPath(r.Paths, s.ID, s.Cwd, nil)
	if path == "" {
		return last
	}
	if fi, err := os.Stat(path); err == nil && fi.ModTime().After(last) {
		last = fi.ModTime()
	}
	// An unreadable directory refuses the session later (unresumable).
	if t, _ := lastSubagentWrite(path); t.After(last) {
		last = t
	}
	return last
}

// lastSubagentWrite is when an agent of the session last wrote its transcript.
// They are under <id>/subagents beside the session's own, a workflow's agents
// some folders deeper. It is zero when there are none.
func lastSubagentWrite(transcript string) (time.Time, error) {
	var last time.Time
	root := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return err
		}
		fi, err := d.Info()
		if err == nil && fi.ModTime().After(last) {
			last = fi.ModTime()
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil // none, or one removed during the walk
	}
	return last, err
}

// CheckTranscript reports why `claude --resume` could not reopen a session: it
// looks for <id>.jsonl in the project folder of the directory it starts in,
// and refuses one with no conversation.
func CheckTranscript(p Paths, id, cwd string) error {
	_, err := resumableTranscript(p, id, cwd)
	return err
}

func resumableTranscript(p Paths, id, cwd string) (string, error) {
	if !validSessionID(id) || cwd == "" {
		return "", errors.New("it has no usable session id or working directory")
	}
	dirs := []string{cwd}
	if target, err := filepath.EvalSymlinks(cwd); err == nil && target != cwd {
		dirs = append(dirs, target)
	}
	for _, dir := range dirs {
		path := filepath.Join(p.projectsDir(), claudeproject.Slug(dir), id+".jsonl")
		f, err := openRegular(path)
		if err != nil {
			continue
		}
		turn := false
		forEachLineUpTo(f, historyLineMax, func(line []byte) bool {
			if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"assistant"`)) {
				return false
			}
			var rec struct {
				Type        string `json:"type"`
				IsSidechain bool   `json:"isSidechain"`
			}
			turn = json.Unmarshal(line, &rec) == nil && !rec.IsSidechain && (rec.Type == "user" || rec.Type == "assistant")
			return turn
		})
		_ = f.Close()
		if turn {
			return path, nil
		}
	}
	return "", errors.New("it has no transcript with a turn in its working directory's project folder, so claude could not resume it")
}

// parkOne parks s, or says why not.
func (r *ParkRequest) parkOne(ctx context.Context, s Session, ancestors map[int]bool) ParkEvent {
	skip := func(format string, a ...any) ParkEvent {
		// A read the cancel cut short says nothing about the session.
		if ctx.Err() != nil {
			return ParkEvent{Session: s, State: ParkLeft, Detail: "the run was cancelled while it was checked; still running"}
		}
		return ParkEvent{Session: s, State: ParkSkipped, Detail: fmt.Sprintf(format, a...)}
	}
	entry, ok := r.Env.ReadEntry(s.Pid)
	if !ok {
		return skip("its registry file (%d.json) is gone", s.Pid)
	}
	want := OutdatedSession{SessionID: s.ID, Pid: s.Pid, Cwd: s.Cwd, Status: entry.Status, ProcStart: entry.ProcStart}

	if ancestors[s.Pid] {
		return skip("this run is inside it")
	}
	if IsBusy(entry.Status) {
		return skip("its status is %q, not idle", entry.Status)
	}
	switch isWorker, err := r.Env.IsWorker(s.Pid); {
	case err != nil:
		return skip("cannot tell whether it is a forgectl worker (%s)", clipDetail(err.Error()))
	case isWorker:
		return skip("it is a forgectl worker; end it with `forgectl surface close`")
	}
	switch ro, err := r.ReadOnly(s.ID); {
	case err != nil:
		return skip("cannot tell whether it is a read-only worker (%s)", clipDetail(err.Error()))
	case ro:
		return skip("it is a read-only worker, which cannot be resumed")
	}
	if why := r.unresumable(s); why != "" {
		return skip("%s", why)
	}
	host, pane, err := r.Env.Locate(ctx, want)
	if err != nil {
		return skip("%s", clipDetail(err.Error()))
	}
	want.Pane = pane
	look := struct {
		ParkEnv
		ParkHost
	}{r.Env, host}

	check := func() (Observation, string) {
		obs := observe(ctx, look, want)
		c := Evaluate(want, obs)
		if c.Readiness != Ready {
			return obs, strings.TrimSuffix(c.Reason, "; retrying")
		}
		return obs, ""
	}
	if _, why := check(); why != "" {
		return skip("%s", why)
	}
	if r.DryRun {
		return ParkEvent{Session: s, State: ParkReady, Detail: fmt.Sprintf("idle, last active %s, pane %s, pid %d", r.lastActivity(s).UTC().Format(time.RFC3339), pane, s.Pid)}
	}
	if err := r.Env.Capture(s.ID); err != nil {
		return skip("could not save its name and tasks (%s)", clipDetail(termsafe.Error(err).Error()))
	}
	// Everything that can change while the capture ran is read again, the
	// terminal last.
	if why := r.unresumable(s); why != "" {
		return skip("%s", why)
	}
	obs, why := check()
	if why != "" {
		return skip("%s", why)
	}
	if ctx.Err() != nil {
		return ParkEvent{Session: s, State: ParkLeft, Detail: "the run was cancelled before the stop; still running"}
	}
	return r.stopAndRecord(context.WithoutCancel(ctx), s, want.ProcStart, host, pane, obs.Pane.ShellPID)
}

// unresumable says why stopping s now could lose it or its work, as far as
// files on disk can tell; "" when nothing does.
func (r *ParkRequest) unresumable(s Session) string {
	if n := liveHolders(r.Paths)[s.ID]; n > 1 {
		return fmt.Sprintf("%d processes run it", n)
	}
	transcript, err := resumableTranscript(r.Paths, s.ID, s.Cwd)
	if err != nil {
		return err.Error()
	}
	now := r.Options.Now()
	last, err := lastSubagentWrite(transcript)
	if err != nil {
		return "cannot tell whether a subagent is working (" + clipDetail(termsafe.Error(err).Error()) + ")"
	}
	if now.Sub(last) < subagentQuiet {
		return fmt.Sprintf("one of its subagents wrote in the last %d minutes, so it may still be working", int(subagentQuiet.Minutes()))
	}
	if r.Idle > 0 && now.Sub(r.lastActivity(s)) < r.Idle {
		return "it was active again during this run"
	}
	asStopped := s
	asStopped.Live, asStopped.Pid = false, 0
	if err := r.CheckResume(asStopped); err != nil {
		return "it could not be resumed: " + clipDetail(termsafe.Error(err).Error())
	}
	return ""
}

// stopAndRecord stops a session that just passed every check. The mark is
// written only after the process is gone, and the pane is closed last, so a
// failure in between leaves a session that `forgectl resume` still finds.
func (r *ParkRequest) stopAndRecord(ctx context.Context, s Session, procStart string, host ParkHost, pane string, shellPID int) ParkEvent {
	fail := func(format string, a ...any) ParkEvent {
		return ParkEvent{Session: s, State: ParkFailed, Detail: fmt.Sprintf(format, a...), Manual: ManualResume(s.ID)}
	}
	if err := r.Env.Terminate(s.Pid); err != nil {
		return fail("could not signal pid %d (%v)", s.Pid, err)
	}
	if !waitUntil(r.Options, r.Options.StopWait, func() bool { return !r.Env.Alive(s.Pid) }) {
		return fail("sent SIGTERM, but pid %d did not exit within %s; not recorded as parked", s.Pid, r.Options.StopWait)
	}
	if err := MarkParked(r.Paths.StoreDir, ParkedMark{ID: s.ID, Cwd: s.Cwd, ParkedAt: r.Options.Now(), Pid: s.Pid, ProcStart: procStart}); err != nil {
		return fail("stopped, but not recorded as parked (%s)", clipDetail(err.Error()))
	}
	detail := "pane " + pane + " closed"
	if err := host.Close(ctx, pane, shellPID); err != nil {
		detail = "pane " + pane + " left open: " + clipDetail(err.Error())
	}
	return ParkEvent{Session: s, State: ParkParked, Detail: detail}
}

// IsWorker implements ParkEnv. Every worker launch sets the drain variable; the
// name is set only when a Claude session launched it.
func (e SystemParkEnv) IsWorker(pid int) (bool, error) {
	env, err := processEnv(pid)
	if err != nil {
		return false, err
	}
	return envValue(env, mail.EnvWorker) != "" || envValue(env, mail.EnvDrainWorker) != "", nil
}

// Capture implements ParkEnv. The record must be from this pass: an older one
// left by a failed write would bring back stale tasks. So would one that lacks
// a task file the snapshot could not read.
func (e SystemParkEnv) Capture(sessionID string) error {
	now := time.Now()
	res := snapshot(e.paths, now, true)
	rec, ok := Load(e.paths.StoreDir, sessionID)
	if ok && !rec.LastSeen.Before(now) {
		return tasksSaved(rec)
	}
	return errors.Join(append([]error{errors.New("the snapshot store has no fresh record for it")}, res.Errs...)...)
}

// tasksSaved reports a task file on disk that rec does not hold. Snapshot skips
// one it cannot read or parse, and keeps an older body if it has one, so a file
// that is unreadable now counts as not saved either way.
func tasksSaved(rec *Record) error {
	present, err := taskIDsIn(rec.TaskDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not list its tasks: %w", termsafe.Error(err))
	}
	missing := append(missingFrom(present, taskIDs(rec.Tasks)), missingFrom(present, taskIDs(ReadTaskDir(rec.TaskDir)))...)
	if len(missing) == 0 {
		return nil
	}
	sortTaskIDs(missing)
	return fmt.Errorf("task file(s) not saved: %s", strings.Join(slices.Compact(missing), ", "))
}

func taskIDs(tasks []Task) []string {
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	return ids
}

// envValue returns the first KEY=VALUE entry's value for key, as getenv would.
func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}
