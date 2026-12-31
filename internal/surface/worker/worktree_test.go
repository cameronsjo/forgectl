package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

// gitRepo makes a repo with one commit and returns its real top. TestMain
// cuts off the developer's git config: a global core.hooksPath would otherwise
// suppress the hook the control below needs to see run.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // RemoveWorktree writes config there
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	top, err := RepoTop(context.Background(), fexec.OSRunner{}, dir)
	if err != nil {
		t.Fatalf("RepoTop: %v", err)
	}
	return top
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := fexec.OSRunner{}.Run(context.Background(), "git", append([]string{"-C", dir}, args...)...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// installHook writes a post-checkout hook that leaves a marker when it runs.
func installHook(t *testing.T, top string) string {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(top, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o750); err != nil {
		t.Fatal(err)
	}
	// #nosec G306 -- a hook must be executable to be a valid control.
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	return marker
}

// TestAddWorktreeRunsNoRepoHooks is the hooksPath control, staged both ways:
// the same hook runs on a plain `git worktree add` and does not run through
// AddWorktree. Without the first half, a machine-wide hooksPath would make the
// second half pass for the wrong reason.
func TestAddWorktreeRunsNoRepoHooks(t *testing.T) {
	top := gitRepo(t)
	marker := installHook(t, top)

	mustGit(t, top, "worktree", "add", "-q", "-b", "control", filepath.Join(t.TempDir(), "control"))
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("control: the hook did not run on a plain worktree add, so this test cannot see it: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	wt, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w1", "feat/w1", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the repo's post-checkout hook ran during AddWorktree")
	}
	if want := WorktreePath(top, "w1"); wt.Path != want {
		t.Errorf("Path = %q, want %q", wt.Path, want)
	}
	head := strings.TrimSpace(mustGit(t, top, "rev-parse", "HEAD"))
	if wt.Base != head {
		t.Errorf("Base = %q, want the checkout's HEAD %q", wt.Base, head)
	}
	if got := strings.TrimSpace(mustGit(t, wt.Path, "branch", "--show-current")); got != "feat/w1" {
		t.Errorf("worktree branch = %q, want feat/w1", got)
	}
}

// TestAddWorktreeUsesAnExistingLocalBranch checks the branch is reused, not
// recreated, and its own commit is the base.
func TestAddWorktreeUsesAnExistingLocalBranch(t *testing.T) {
	top := gitRepo(t)
	mustGit(t, top, "branch", "existing")
	mustGit(t, top, "commit", "-q", "--allow-empty", "-m", "on main")

	wt, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w2", "existing", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	want := strings.TrimSpace(mustGit(t, top, "rev-parse", "existing"))
	if wt.Base != want {
		t.Errorf("Base = %q, want the existing branch tip %q", wt.Base, want)
	}
}

// TestAddWorktreeRefusesASymlinkedClaudeDir: a repo can commit .claude as a
// symlink. Following it would put the worktree, and the worker with its
// looser fallback posture, outside the repo.
func TestAddWorktreeRefusesASymlinkedClaudeDir(t *testing.T) {
	for _, linked := range []string{".claude", ".claude/worktrees"} {
		t.Run(linked, func(t *testing.T) {
			top := gitRepo(t)
			outside := t.TempDir()
			link := filepath.Join(top, linked)
			if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}

			_, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w3", "feat/w3", baseOf(t, top))
			if !errors.Is(err, ErrUnsafeWorktreeRoot) {
				t.Fatalf("err = %v, want ErrUnsafeWorktreeRoot", err)
			}
			entries, _ := os.ReadDir(outside)
			if len(entries) != 0 {
				t.Errorf("something was created through the symlink: %v", entries)
			}
		})
	}
}

// TestAddWorktreeRefusesAnExistingPath keeps a second launch from reusing a
// directory a previous worker may still hold work in.
func TestAddWorktreeRefusesAnExistingPath(t *testing.T) {
	top := gitRepo(t)
	if err := os.MkdirAll(WorktreePath(top, "w4"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w4", "feat/w4", baseOf(t, top)); err == nil {
		t.Fatal("AddWorktree reused an existing directory")
	}
}

func TestAddWorktreeRefusesBadNamesAndBranches(t *testing.T) {
	top := gitRepo(t)
	for _, tc := range []struct {
		name, branch string
		want         error
	}{
		{"../escape", "feat/x", ErrInvalidName},
		{"a/b", "feat/x", ErrInvalidName},
		{"-flag", "feat/x", ErrInvalidName},
		{"Upper", "feat/x", ErrInvalidName},
		{"", "feat/x", ErrInvalidName},
		{"ok", "-b", ErrInvalidBranch},
		{"ok", "feat/../x", ErrInvalidBranch},
		{"ok", "feat\x1b[31m", ErrInvalidBranch},
		{"ok", "", ErrInvalidBranch},
	} {
		_, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, tc.name, tc.branch, baseOf(t, top))
		if !errors.Is(err, tc.want) {
			t.Errorf("AddWorktree(%q, %q) err = %v, want %v", tc.name, tc.branch, err, tc.want)
		}
	}
	if _, err := os.Lstat(filepath.Join(top, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused call still created .claude")
	}
}

// TestRepoTopFromAWorkerWorktreeIsTheMainCheckout: a launch run from inside a
// worker's worktree must key the same ledger and use the same worktree root
// as one run from the main checkout.
func TestRepoTopFromAWorkerWorktreeIsTheMainCheckout(t *testing.T) {
	top := gitRepo(t)
	wt, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w5", "feat/w5", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	got, err := RepoTop(context.Background(), fexec.OSRunner{}, wt.Path)
	if err != nil {
		t.Fatalf("RepoTop: %v", err)
	}
	if got != top {
		t.Errorf("RepoTop from the worker worktree = %q, want the main checkout %q", got, top)
	}
}

// headOf is top's HEAD commit.
func headOf(t *testing.T, top string) string {
	t.Helper()
	return strings.TrimSpace(mustGit(t, top, "rev-parse", "HEAD"))
}

// baseOf is a base func returning top's HEAD commit at call time.
func baseOf(t *testing.T, top string) func() (string, error) {
	t.Helper()
	return func() (string, error) { return headOf(t, top), nil }
}

// TestAddWorktreeStartsAtTheGivenBase: a new branch starts at the commit
// base returns, not at the checkout's HEAD (forgectl#1061); nothing but a
// full commit id is accepted; and an existing branch never asks for a base.
func TestAddWorktreeStartsAtTheGivenBase(t *testing.T) {
	ctx := context.Background()
	top := gitRepo(t)
	base := headOf(t, top)
	mustGit(t, top, "commit", "-q", "--allow-empty", "-m", "a worker moved HEAD")
	wt, err := AddWorktree(ctx, fexec.OSRunner{}, top, "w", "feat", func() (string, error) { return base, nil })
	if err != nil {
		t.Fatal(err)
	}
	if wt.Base != base {
		t.Fatalf("new branch started at %s, want the given base %s", wt.Base, base)
	}
	for _, bad := range []string{"", "HEAD", "main", "refs/remotes/origin/main", base[:12]} {
		if _, err := AddWorktree(ctx, fexec.OSRunner{}, top, "x", "feat-x", func() (string, error) { return bad, nil }); err == nil {
			t.Fatalf("AddWorktree accepted base %q", bad)
		}
	}
	mustGit(t, top, "branch", "existing")
	asked := false
	if _, err := AddWorktree(ctx, fexec.OSRunner{}, top, "e", "existing", func() (string, error) { asked = true; return "", errors.New("offline") }); err != nil || asked {
		t.Fatalf("an existing branch asked for a base (asked=%v, err=%v)", asked, err)
	}
}

// TestBranchFrom pins what a launch records as BranchFrom.
func TestBranchFrom(t *testing.T) {
	ctx := context.Background()
	run := fexec.OSRunner{}
	top := gitRepo(t)
	wt, err := AddWorktree(ctx, run, top, "fresh", "worker/fresh", baseOf(t, top))
	if err != nil || wt.BranchFrom != BranchNew {
		t.Fatalf("new branch: %+v, %v; want BranchFrom %q", wt, err, BranchNew)
	}

	mustGit(t, top, "branch", "worker/local")
	wt, err = AddWorktree(ctx, run, top, "local", "worker/local", baseOf(t, top))
	if err != nil || wt.BranchFrom != BranchLocal {
		t.Fatalf("local branch: %+v, %v; want BranchFrom %q", wt, err, BranchLocal)
	}

	mustGit(t, top, "branch", "worker/remote")
	mustGit(t, top, "remote", "add", "origin", top)
	mustGit(t, top, "fetch", "-q", "origin")
	mustGit(t, top, "branch", "-D", "worker/remote")
	wt, err = AddWorktree(ctx, run, top, "remote", "worker/remote", baseOf(t, top))
	if err != nil || wt.BranchFrom != BranchOrigin {
		t.Fatalf("origin branch: %+v, %v; want BranchFrom %q", wt, err, BranchOrigin)
	}
}

// TestRepoTopOutsideARepoNamesTheFix pins forgectl#1095: outside a git
// checkout the error says what to do (--repo, or cd), not git's command line.
func TestRepoTopOutsideARepoNamesTheFix(t *testing.T) {
	dir := t.TempDir()
	_, err := RepoTop(context.Background(), fexec.OSRunner{}, dir)
	if err == nil {
		t.Fatal("RepoTop outside a repo succeeded")
	}
	msg := err.Error()
	if !strings.Contains(msg, "not inside a git checkout") || !strings.Contains(msg, "--repo") {
		t.Errorf("error = %q; want it to say so and name --repo", msg)
	}
	if strings.Contains(msg, "rev-parse") || strings.Contains(msg, "protocol.allow") {
		t.Errorf("error = %q; want no git command line", msg)
	}
}

type countingGitRunner struct {
	fexec.OSRunner
	calls int
}

func (r *countingGitRunner) RunWithEnvFiltered(ctx context.Context, env map[string]string, unset []string, name string, args ...string) (string, error) {
	r.calls++
	return r.OSRunner.RunWithEnvFiltered(ctx, env, unset, name, args...)
}

func TestRepoTop_SpawnsSingleGitRevParse(t *testing.T) {
	top := gitRepo(t)
	wt, err := AddWorktree(context.Background(), fexec.OSRunner{}, top, "w-one-git", "feat/w-one-git", baseOf(t, top))
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	for name, dir := range map[string]string{"main": top, "linked worktree": wt.Path} {
		t.Run(name, func(t *testing.T) {
			counter := &countingGitRunner{}
			got, err := RepoTop(context.Background(), counter, dir)
			if err != nil {
				t.Fatalf("RepoTop: %v", err)
			}
			if got != top {
				t.Errorf("RepoTop(%q) = %q, want %q", dir, got, top)
			}
			if counter.calls != 1 {
				t.Errorf("RepoTop spawned %d git calls, want 1", counter.calls)
			}
		})
	}
}
