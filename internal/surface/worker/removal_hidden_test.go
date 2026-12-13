package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

// hiddenSetup returns a repository whose HEAD tracks "tracked" and "link",
// and a worker worktree started at that HEAD.
func hiddenSetup(t *testing.T) (top string, wt Worktree) {
	t.Helper()
	top = gitRepo(t)
	writeFile(t, filepath.Join(top, "tracked"), "committed\n")
	if err := os.Symlink("tracked", filepath.Join(top, "link")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, top, "add", "tracked", "link")
	mustGit(t, top, "commit", "-q", "-m", "tracked")
	wt, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w", "feat", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	return top, wt
}

func hiddenBlocker(b []string) bool {
	return slices.ContainsFunc(b, func(s string) bool { return strings.Contains(s, "skip-worktree or assume-unchanged") })
}

// An edit to a tracked file marked skip-worktree or assume-unchanged is
// invisible to git status, and git worktree remove deletes it (CAM-2965).
// close keeps the worktree, naming the file; a flagged file that still holds
// HEAD's content, or that is not on disk, keeps nothing. Mutation: drop the
// hiddenEdits call from InspectWorktree (every "keeps" case fails: the
// blockers are empty and RemoveWorktree deletes the edit).
func TestInspectWorktreeKeepsHiddenEdits(t *testing.T) {
	ctx := context.Background()
	run := fexec.OSRunner{}

	cases := map[string]struct {
		stage func(t *testing.T, wt Worktree)
		keep  bool
	}{
		"skip-worktree file edited": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked")
			writeFile(t, filepath.Join(wt.Path, "tracked"), "local edit\n")
		}, true},
		"assume-unchanged file edited": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--assume-unchanged", "tracked")
			writeFile(t, filepath.Join(wt.Path, "tracked"), "local edit\n")
		}, true},
		"skip-worktree file edited to the same size": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked")
			writeFile(t, filepath.Join(wt.Path, "tracked"), "COMMITTED\n")
		}, true},
		"skip-worktree symbolic link repointed": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "link")
			if err := os.Remove(filepath.Join(wt.Path, "link")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("elsewhere", filepath.Join(wt.Path, "link")); err != nil {
				t.Fatal(err)
			}
		}, true},
		"skip-worktree file replaced by a directory": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked")
			if err := os.Remove(filepath.Join(wt.Path, "tracked")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(wt.Path, "tracked"), 0o750); err != nil {
				t.Fatal(err)
			}
		}, true},
		"skip-worktree file unedited": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked", "link")
		}, false},
		"assume-unchanged file unedited": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--assume-unchanged", "tracked", "link")
		}, false},
		"skip-worktree file absent, as sparse checkout leaves it": {func(t *testing.T, wt Worktree) {
			mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked")
			if err := os.Remove(filepath.Join(wt.Path, "tracked")); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			top, wt := hiddenSetup(t)
			c.stage(t, wt)
			if s := mustGit(t, wt.Path, "status", "--porcelain", "--ignored"); strings.TrimSpace(s) != "" {
				t.Fatalf("the staging is visible to git status, so it tests nothing: %q", s)
			}
			f, err := InspectWorktree(ctx, run, top, "w", wt.Base)
			if err != nil {
				t.Fatalf("InspectWorktree: %v", err)
			}
			b := RemovalBlockers(f)
			if !c.keep {
				if len(b) != 0 || len(f.HiddenEdits) != 0 {
					t.Fatalf("blockers %q, hidden %q; want none", b, f.HiddenEdits)
				}
				if err := RemoveWorktree(ctx, run, top, f.Path); err != nil {
					t.Fatalf("RemoveWorktree: %v", err)
				}
				return
			}
			if !hiddenBlocker(b) || len(f.HiddenEdits) != 1 {
				t.Fatalf("blockers %q, hidden %q; want the flagged file named", b, f.HiddenEdits)
			}
		})
	}
}

// failingLsFilesV fails `git ls-files -v` and runs every other call.
type failingLsFilesV struct{ fexec.OSRunner }

func (r failingLsFilesV) RunWithEnvFiltered(ctx context.Context, env map[string]string, unset []string, name string, args ...string) (string, error) {
	if slices.Contains(args, "ls-files") && slices.Contains(args, "-v") {
		return "", errors.New("ls-files failed")
	}
	return r.OSRunner.RunWithEnvFiltered(ctx, env, unset, name, args...)
}

// A failed flag listing keeps the worktree: InspectWorktree returns the
// error, which close reads as "keep". Mutation: ignore the listing's error
// in hiddenEdits (InspectWorktree succeeds with no blockers).
func TestInspectWorktreeKeepsOnAFailedFlagListing(t *testing.T) {
	top, wt := hiddenSetup(t)
	_, err := InspectWorktree(context.Background(), failingLsFilesV{}, top, "w", wt.Base)
	if err == nil || !strings.Contains(err.Error(), "skip-worktree and assume-unchanged") {
		t.Fatalf("InspectWorktree error = %v, want the listing's failure", err)
	}
}

// The squash-merged path: a branch whose only blocker is unpushed commits
// asks GitHub for a merged pull request, and one at its tip lifts that
// blocker. A hidden edit is not lifted by it, and GitHub is not asked.
// Mutation: drop the HiddenEdits blocker from RemovalBlockers (NeedsMergeProof
// turns true and the merged facts have no blockers).
func TestMergedPRDoesNotLiftHiddenEdits(t *testing.T) {
	ctx := context.Background()
	top, wt := hiddenSetup(t)
	mustGit(t, wt.Path, "commit", "-q", "--allow-empty", "-m", "squash-merged work")
	mustGit(t, wt.Path, "update-index", "--skip-worktree", "tracked")
	writeFile(t, filepath.Join(wt.Path, "tracked"), "local edit\n")
	f, err := InspectWorktree(ctx, fexec.OSRunner{}, top, "w", wt.Base)
	if err != nil {
		t.Fatalf("InspectWorktree: %v", err)
	}
	if f.NeedsMergeProof() {
		t.Fatalf("NeedsMergeProof is true with a hidden edit: %+v", f)
	}
	f.MergedPR = 7
	if b := RemovalBlockers(f); len(b) != 1 || !hiddenBlocker(b) {
		t.Fatalf("blockers with a merged PR %q, want only the hidden edit", b)
	}
}
