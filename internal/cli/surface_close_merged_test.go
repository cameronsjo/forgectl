//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

const mergedTestRepoID = 42

// closedCloser closes every workspace it is asked to.
type closedCloser struct{}

func (closedCloser) Close(context.Context, backend.Ref) backend.CloseResult {
	return backend.NewCloseClosed()
}

// stubGH runs git for real and answers gh with answer, counting the gh calls.
func stubGH(answer func() (string, error)) (*exec.FakeRunner, func() int) {
	run := &exec.FakeRunner{}
	run.RunFunc = func(name string, args []string) (string, error) {
		if name == "gh" {
			return answer()
		}
		return exec.OSRunner{}.Run(context.Background(), name, args...)
	}
	return run, func() int {
		n := 0
		for _, c := range run.Calls {
			if c.Name == "gh" {
				n++
			}
		}
		return n
	}
}

func prAnswer(repoID int, state, branch, oid string) func() (string, error) {
	return prAnswerFrom(repoID, repoID, state, branch, oid)
}

// prAnswerFrom is prAnswer for a PR whose head branch is in repository headID.
func prAnswerFrom(repoID, headID int, state, branch, oid string) func() (string, error) {
	return func() (string, error) {
		return fmt.Sprintf(`{"data":{"repository":{"databaseId":%d,"pullRequests":{"pageInfo":{"hasNextPage":false},"nodes":[{"number":7,"state":%q,"headRefName":%q,"headRefOid":%q,"headRepository":{"databaseId":%d}}]}}}}`, repoID, state, branch, oid, headID), nil
	}
}

// mergedWorktree makes a repo with worker w1's worktree on feat/w1, one commit
// past its base and with no upstream, as a squash merge with branch deletion
// leaves it.
func mergedWorktree(t *testing.T) (top, path, base, tip string) {
	t.Helper()
	top = dryRunRepo(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	base = strings.TrimSpace(gitIn(t, top, "rev-parse", "HEAD"))
	path = worker.WorktreePath(top, "w1")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	gitIn(t, top, "worktree", "add", "-q", "-b", "feat/w1", path)
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte(".env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, path, "add", ".gitignore")
	gitIn(t, path, "commit", "-q", "-m", "work")
	return top, path, base, strings.TrimSpace(gitIn(t, path, "rev-parse", "HEAD"))
}

// The GitHub read can take seconds. Work that appears in the worktree while it
// runs is judged too, though git worktree remove would not refuse it.
func TestCloseJudgesTheWorktreeAgainAfterTheGitHubRead(t *testing.T) {
	cases := map[string]struct {
		during func(t *testing.T, path string)
		want   string
	}{
		"an ignored file": {func(t *testing.T, path string) {
			if err := os.WriteFile(filepath.Join(path, ".env"), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
		}, "git status"},
		"a commit on a detached HEAD": {func(t *testing.T, path string) {
			gitIn(t, path, "checkout", "-q", "--detach")
			gitIn(t, path, "commit", "-q", "--allow-empty", "-m", "late")
		}, "detached"},
		"a commit on the branch": {func(t *testing.T, path string) {
			gitIn(t, path, "commit", "-q", "--allow-empty", "-m", "late")
		}, "beyond the worktree's base"},
		"another branch": {func(t *testing.T, path string) {
			gitIn(t, path, "checkout", "-q", "-b", "other")
		}, "beyond the worktree's base"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			top, path, base, tip := mergedWorktree(t)
			row := worker.Row{Name: "w1", Branch: "feat/w1", Base: base, GitHubRepo: "o/r", GitHubRepoID: mergedTestRepoID}
			run, calls := stubGH(func() (string, error) {
				c.during(t, path)
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", tip)()
			})
			facts, err := inspectForClose(t.Context(), run, top, row)
			if err != nil || calls() != 1 {
				t.Fatalf("inspectForClose: %v after %d gh call(s)", err, calls())
			}
			if b := strings.Join(worker.RemovalBlockers(facts), "; "); !strings.Contains(b, c.want) {
				t.Fatalf("blockers %q, want one naming %q", b, c.want)
			}
		})
	}
}

// TestCloseRemovesASquashMergedWorktree is CAM-2946: the PR was squash-merged
// and its remote branch deleted, so the tip is on no branch but the worker's
// own. Only a merged PR from that branch at exactly that tip lets close (and
// its preview) remove the worktree.
func TestCloseRemovesASquashMergedWorktree(t *testing.T) {
	ghDown := func() (string, error) { return "", errors.New("gh: HTTP 502") }
	cases := map[string]struct {
		// answer builds gh's reply from the worktree's tip and its base.
		answer  func(tip, base string) func() (string, error)
		edit    func(t *testing.T, path string, row *worker.Row)
		removed bool
		ghCalls int
	}{
		"merged at the tip": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", tip)
			},
			removed: true, ghCalls: 1,
		},
		"merged at another tip": {
			answer: func(_, base string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", base)
			},
			ghCalls: 1,
		},
		"merged from another branch": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w2", tip)
			},
			ghCalls: 1,
		},
		"merged at the tip from a fork": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswerFrom(mergedTestRepoID, 99, "MERGED", "feat/w1", tip)
			},
			ghCalls: 1,
		},
		"merged at the tip, but git hides an untracked file": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", tip)
			},
			edit: func(t *testing.T, path string, _ *worker.Row) {
				gitIn(t, path, "config", "status.showUntrackedFiles", "no")
				if err := os.WriteFile(filepath.Join(path, "notes"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		"open": {
			answer:  func(tip, _ string) func() (string, error) { return prAnswer(mergedTestRepoID, "OPEN", "feat/w1", tip) },
			ghCalls: 1,
		},
		"closed unmerged": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "CLOSED", "feat/w1", tip)
			},
			ghCalls: 1,
		},
		"gh fails": {
			answer:  func(_, _ string) func() (string, error) { return ghDown },
			ghCalls: 1,
		},
		"the repository's id changed": {
			answer:  func(tip, _ string) func() (string, error) { return prAnswer(99, "MERGED", "feat/w1", tip) },
			ghCalls: 1,
		},
		"no recorded repository": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", tip)
			},
			edit: func(_ *testing.T, _ string, row *worker.Row) { row.GitHubRepo, row.GitHubRepoID = "", 0 },
		},
		"merged at the tip, but a file is untracked": {
			answer: func(tip, _ string) func() (string, error) {
				return prAnswer(mergedTestRepoID, "MERGED", "feat/w1", tip)
			},
			edit: func(t *testing.T, path string, _ *worker.Row) {
				if err := os.WriteFile(filepath.Join(path, "notes"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			top, path, base, tip := mergedWorktree(t)

			encoded, err := testHerdrRef(t).MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			row := worker.Row{
				Name: "w1", Branch: "feat/w1", StartedAt: time.Now().Add(-time.Hour).UTC().Truncate(time.Second),
				GitHubRepo: "o/r", GitHubRepoID: mergedTestRepoID,
			}
			if c.edit != nil {
				c.edit(t, path, &row)
			}
			led, err := worker.Open(top, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := led.Begin(row); err != nil {
				t.Fatal(err)
			}
			if err := led.Update("w1", func(r *worker.Row) {
				r.Stage, r.Worktree, r.Base, r.Ref = worker.StageLaunched, path, base, encoded
			}); err != nil {
				t.Fatal(err)
			}
			rows, err := led.Rows()
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows %+v, %v", rows, err)
			}
			row = rows[0]

			planRun, planCalls := stubGH(c.answer(tip, base))
			plan := planClose(t.Context(), row, false, time.Now(), func(ctx context.Context) (worker.WorktreeFacts, error) {
				return inspectForClose(ctx, planRun, top, row)
			})
			wantPlan := closeWorktreeWouldKeep
			if c.removed {
				wantPlan = closeWorktreeWouldRemove
			}
			if plan.Worktree != wantPlan || planCalls() != c.ghCalls {
				t.Errorf("preview: worktree %q after %d gh call(s), want %q after %d (kept: %q)", plan.Worktree, planCalls(), wantPlan, c.ghCalls, plan.KeptBecause)
			}

			run, calls := stubGH(c.answer(tip, base))
			res := closeWorker(t.Context(), row, false, time.Now(), realCloseSteps(run, closedCloser{}, led, top, row))
			want := closeWorktreeKept
			if c.removed {
				want = closeWorktreeRemoved
			}
			if res.Worktree != want || res.Forgotten != c.removed || calls() != c.ghCalls {
				t.Errorf("close: %+v after %d gh call(s), want worktree %q after %d", res, calls(), want, c.ghCalls)
			}
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) != c.removed {
				t.Errorf("worktree on disk: stat says %v, want removed = %v", err, c.removed)
			}
			// The branch stays whatever happened to the worktree.
			if got := strings.TrimSpace(gitIn(t, top, "rev-parse", "refs/heads/feat/w1")); got != tip {
				t.Errorf("branch at %s, want %s", got, tip)
			}
		})
	}
}
