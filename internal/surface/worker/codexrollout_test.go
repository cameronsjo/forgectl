package worker

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// codexStart is just before the captured session in testdata started.
var codexStart = time.Date(2026, 12, 24, 5, 20, 0, 0, time.UTC)

// putRollout writes the captured rollout for cwd, with each old/new pair in
// edits replaced, and returns its path with symlinks resolved, as
// FindCodexRollout reports it: on macOS t.TempDir is behind one.
func putRollout(t *testing.T, home, day, id, cwd string, edits ...string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(append([]string{"@CWD@", filepath.ToSlash(cwd)}, edits...)...).Replace(string(b))
	dir := filepath.Join(home, "sessions", filepath.FromSlash(day))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil { //nolint:gosec // G703: a path under t.TempDir
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestReadCodexRollout(t *testing.T) {
	path := putRollout(t, t.TempDir(), "2026/12/24", "a", "/w")
	s, err := ReadCodexRollout(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := (CodexTokens{Input: 3000, CachedInput: 1200, Output: 150, ReasoningOutput: 30, Total: 3150}); s.Tokens != want {
		t.Errorf("tokens = %+v, want %+v", s.Tokens, want)
	}
	if !reflect.DeepEqual(s.Models, []string{"gpt-5.5"}) {
		t.Errorf("models = %q", s.Models)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("turns = %+v, want 2", s.Turns)
	}
	if got, want := s.Turns[1].Tokens, (CodexTokens{Input: 2000, CachedInput: 800, Output: 100, ReasoningOutput: 20, Total: 2100}); got != want {
		t.Errorf("second turn tokens = %+v, want %+v", got, want)
	}
	for i, turn := range s.Turns {
		if turn.State != CodexTurnDone || turn.EndedAt == nil || turn.ID == "" {
			t.Errorf("turn %d = %+v, want done with an end", i, turn)
		}
	}
}

func TestReadCodexRollout_UnfinishedTurns(t *testing.T) {
	const (
		started = `{"timestamp":"2026-12-24T05:20:40Z","type":"event_msg","payload":{"type":"task_started","turn_id":"%"}}`
		usage   = `{"timestamp":"2026-12-24T05:20:41Z","type":"token_usage_record","payload":{"turn_id":"%","usage":{"input_tokens":10,"total_tokens":10}}}`
		// What codex writes when the context overflows: the running total
		// becomes the window size, and the turn ends with an error.
		overflow = `{"timestamp":"2026-12-24T05:20:41Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":0,"total_tokens":258400}}}}`
		failed   = `{"timestamp":"2026-12-24T05:20:42Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"%","last_agent_message":null,"error":{"message":"ran out of room","codex_error_info":"context_window_exceeded"}}}`
		aborted  = `{"timestamp":"2026-12-24T05:20:42Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"%","reason":"interrupted"}}`
	)
	turn := func(line, id string) string { return strings.ReplaceAll(line, "%", id) }
	huge := `{"type":"response_item","payload":"` + strings.Repeat("x", maxRolloutLine) + `"}`
	for name, tc := range map[string]struct {
		lines  []string
		states []string
		total  int64
	}{
		"still running":           {[]string{turn(started, "a"), turn(usage, "a"), turn(usage, "a")}, []string{CodexTurnWorking}, 20},
		"interrupted":             {[]string{turn(started, "a"), turn(usage, "a"), turn(aborted, "a")}, []string{CodexTurnAborted}, 10},
		"no end before the next":  {[]string{turn(started, "a"), turn(started, "b"), turn(usage, "b")}, []string{CodexTurnAborted, CodexTurnWorking}, 10},
		"context overflow":        {[]string{turn(started, "a"), turn(usage, "a"), turn(started, "b"), overflow, turn(failed, "b")}, []string{CodexTurnAborted, CodexTurnFailed}, 10},
		"end of another turn":     {[]string{turn(started, "a"), turn(aborted, "z")}, []string{CodexTurnWorking}, 0},
		"huge line, then a turn":  {[]string{huge, turn(started, "a"), turn(usage, "a")}, []string{CodexTurnWorking}, 10},
		"half-written final line": {[]string{turn(started, "a"), turn(usage, "a"), turn(aborted, "a")[:60]}, []string{CodexTurnWorking}, 10},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "r.jsonl")
			if err := os.WriteFile(path, []byte(strings.Join(tc.lines, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := ReadCodexRollout(path)
			if err != nil {
				t.Fatal(err)
			}
			var states []string
			var sum int64
			for _, turn := range s.Turns {
				states = append(states, turn.State)
				sum += turn.Tokens.Total
			}
			if !reflect.DeepEqual(states, tc.states) || s.Tokens.Total != tc.total || sum != tc.total {
				t.Errorf("states %q, total %d, turn sum %d; want %q, %d", states, s.Tokens.Total, sum, tc.states, tc.total)
			}
		})
	}
}

func TestFindCodexRollout(t *testing.T) {
	const day = "2026/12/24"
	const stamp = `"timestamp":"2026-12-24T05:20:40.035Z"`
	home, wt := t.TempDir(), t.TempDir()
	if _, _, err := FindCodexRollout(home, wt, codexStart); !errors.Is(err, ErrNoCodexSession) {
		t.Fatalf("no sessions dir: err = %v", err)
	}
	// None of these is the worker's: another directory, a session from before
	// the launch, a `codex exec` the worker ran, and a subagent.
	putRollout(t, home, day, "other", t.TempDir())
	putRollout(t, home, day, "before", wt, stamp, `"timestamp":"2026-12-24T05:10:00Z"`)
	putRollout(t, home, day, "exec", wt, `"source":"vscode"`, `"source":"exec"`)
	putRollout(t, home, day, "sub", wt, `"source":"vscode"`, `"source":{"subagent":"review"}`)
	putRollout(t, home, day, "sub2", wt, `"thread_source":"user"`, `"thread_source":"subagent"`)
	if p, _, err := FindCodexRollout(home, wt, codexStart); !errors.Is(err, ErrNoCodexSession) {
		t.Fatalf("found %q, err %v; want no session", p, err)
	}
	first := putRollout(t, home, day, "first", wt)
	if p, older, err := FindCodexRollout(home, wt, codexStart); err != nil || p != first || older != 0 {
		t.Errorf("found %q, older %d, err %v; want %q", p, older, err, first)
	}
	// A later session in the same worktree is the current one, though its file
	// sorts first.
	next := putRollout(t, home, day, "a-next", wt, stamp, `"timestamp":"2026-12-24T06:00:00Z"`)
	if p, older, err := FindCodexRollout(home, wt, codexStart); err != nil || p != next || older != 1 {
		t.Errorf("found %q, older %d, err %v; want %q and 1 older", p, older, err, next)
	}
}

// The worktree and codex's sessions directory may each be reached through a
// symlink, and day directories from before the launch are not read.
func TestFindCodexRollout_SymlinksAndDays(t *testing.T) {
	home, wt := t.TempDir(), t.TempDir()
	want := putRollout(t, home, "2026/12/24", "a", wt)
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(wt, link); err != nil {
		t.Skip(err)
	}
	if p, _, err := FindCodexRollout(home, link, codexStart); err != nil || p == "" {
		t.Errorf("worktree through a symlink: %q, %v", p, err)
	}
	home2 := t.TempDir()
	if err := os.Symlink(filepath.Join(home, "sessions"), filepath.Join(home2, "sessions")); err != nil {
		t.Fatal(err)
	}
	if p, _, err := FindCodexRollout(home2, wt, codexStart); err != nil || filepath.Base(p) != filepath.Base(want) {
		t.Errorf("sessions through a symlink: %q, %v", p, err)
	}

	putRollout(t, home, "2026/12/20", "old", wt)
	putRollout(t, home, "2025/12/30", "older", wt)
	files, err := rolloutsSince(filepath.Join(home, "sessions"), codexStart)
	if err != nil || len(files) != 1 {
		t.Errorf("files = %q, %v; want only the launch day's", files, err)
	}
}
