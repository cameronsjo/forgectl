package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// A sparse checkout flags every path outside its cone and leaves it off
// disk: they keep nothing, read through real git.
func TestInspectWorktreeIgnoresASparseCheckoutsAbsentPaths(t *testing.T) {
	const n = 2000
	top := gitRepo(t)
	dir := filepath.Join(top, "out")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		writeFile(t, filepath.Join(dir, strconv.Itoa(i)), "x")
	}
	writeFile(t, filepath.Join(top, "kept"), "in the cone\n")
	mustGit(t, top, "add", ".")
	mustGit(t, top, "commit", "-q", "-m", "many")
	ctx := context.Background()
	wt, err := AddWorktree(ctx, fexec.OSRunner{}, top, "w", "feat", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	mustGit(t, wt.Path, "sparse-checkout", "set", "--no-cone", "/kept")
	if _, err := os.Stat(filepath.Join(wt.Path, "out")); !os.IsNotExist(err) {
		t.Fatalf("sparse checkout left out/ on disk: %v", err)
	}
	if listing := mustGit(t, wt.Path, "ls-files", "-v"); strings.Count(listing, "S out/") != n {
		// Seen on one Mac and not reproduced elsewhere (#1770), so say what
		// git and the listing were, not only the count.
		t.Errorf("%d skip-worktree paths, want %d; ls-files -v starts: %.300q", strings.Count(listing, "S out/"), n, listing)
		for _, args := range [][]string{{"--version"}, {"sparse-checkout", "list"}, {"config", "--list", "--show-scope"}} {
			out, err := fexec.OSRunner{}.Run(ctx, "git", append([]string{"-C", wt.Path}, args...)...)
			t.Logf("git %v: err %v\n%s", args, err, out)
		}
		t.FailNow()
	}
	f, err := InspectWorktree(ctx, fexec.OSRunner{}, top, "w", wt.Base)
	if err != nil {
		t.Fatalf("InspectWorktree: %v", err)
	}
	if b := RemovalBlockers(f); len(b) != 0 {
		t.Fatalf("blockers %q, want none for absent flagged paths", b)
	}
}

// fakeFlagGit answers hiddenEdits' three git calls: listing for ls-files,
// tree for ls-tree, and sha1 for the object format.
func fakeFlagGit(listing, tree string) func(...string) (string, error) {
	return func(args ...string) (string, error) {
		switch args[0] {
		case "ls-files":
			return listing, nil
		case "ls-tree":
			return tree, nil
		default:
			return "sha1\n", nil
		}
	}
}

// Hundreds of thousands of flagged paths, as a large monorepo's sparse
// checkout flags, must be checked well inside close's 60s timeout.
// Mutation: look the flagged paths up with slices.Contains, as the first
// version did (the check runs for minutes and the bound fails).
func TestHiddenEditsScalesToALargeSparseCheckout(t *testing.T) {
	const n = 200000
	var listing, tree strings.Builder
	for i := range n {
		p := "services/some-team/some-component/src/generated/" + strconv.Itoa(i) + ".go"
		listing.WriteString("S " + p + "\x00")
		tree.WriteString("100644 blob 0123456789012345678901234567890123456789\t" + p + "\x00")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		got, err := hiddenEdits(ctx, t.TempDir(), fakeFlagGit(listing.String(), tree.String()))
		if err == nil && len(got) != 0 {
			err = errors.New("absent paths reported as edits")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hiddenEdits: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("hiddenEdits still running after 10s with %d flagged paths", n)
	}
	t.Logf("%d flagged paths checked in %s", n, time.Since(start))
}

// A context that ends while the listing is parsed stops the check with an
// error, which keeps the worktree, even when nothing in it is flagged.
// Mutation: drop the ctx check from the listing loop (hiddenEdits returns
// no error and no edits).
func TestHiddenEditsStopsOnACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hiddenEdits(ctx, t.TempDir(), fakeFlagGit("H a\x00H b\x00", "")); !errors.Is(err, context.Canceled) {
		t.Fatalf("hiddenEdits error = %v, want context.Canceled", err)
	}
}
