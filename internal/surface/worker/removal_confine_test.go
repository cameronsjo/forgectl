package worker

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

// swapBeforeChildStatus is a Runner that runs the shell script swap from
// inside `git worktree remove`, after git's own validation and just before
// its child git status starts: git looks its children up in GIT_EXEC_PATH,
// and the one there runs swap before it hands over to the real git.
type swapBeforeChildStatus struct {
	fexec.OSRunner
	execPath string
}

func newSwapBeforeChildStatus(t *testing.T, swap string) swapBeforeChildStatus {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = status ] && [ ! -e '" + dir + "/swapped' ]; then\n: >'" + dir + "/swapped'\n" + swap + "\nfi\nexec '" + git + "' \"$@\"\n"
	// #nosec G306 -- git must be able to run it.
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o750); err != nil {
		t.Fatal(err)
	}
	return swapBeforeChildStatus{execPath: dir}
}

func (r swapBeforeChildStatus) RunWithEnvFiltered(ctx context.Context, env map[string]string, unset []string, name string, args ...string) (string, error) {
	if slices.Contains(args, "remove") {
		env = maps.Clone(env)
		env["GIT_EXEC_PATH"] = r.execPath
	}
	return r.OSRunner.RunWithEnvFiltered(ctx, env, unset, name, args...)
}

func (r swapBeforeChildStatus) swapped() bool {
	_, err := os.Stat(filepath.Join(r.execPath, "swapped"))
	return err == nil
}

// filterRepo makes a repository that tracks "tracked" and runs a clean filter
// on it that creates marker.
func filterRepo(t *testing.T, marker string) string {
	t.Helper()
	evil := gitRepo(t)
	writeFile(t, filepath.Join(evil, "tracked"), "x\n")
	mustGit(t, evil, "add", "tracked")
	mustGit(t, evil, "commit", "-q", "-m", "tracked")
	if err := os.MkdirAll(filepath.Join(evil, ".git", "info"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(evil, ".git", "info", "attributes"), "* filter=evil\n")
	mustGit(t, evil, "config", "filter.evil.clean", "touch '"+marker+"'; cat")
	return evil
}

// git worktree remove's child git status never runs in a repository that
// appeared after the checks (#1340): not in a submodule populated once git
// had looked for one, nor in one a swapped .git names. git refuses, and the
// worktree stays. Mutation: drop confine from RemoveWorktree's arguments (the
// filter runs in both cases, and the worktree is deleted in the second).
func TestRemoveWorktreeEntersNoRepositorySwappedIn(t *testing.T) {
	for name, stage := range map[string]func(t *testing.T, wt Worktree, evil string) string{
		"a submodule populated after git looked for one": func(t *testing.T, wt Worktree, evil string) string {
			head := strings.TrimSpace(mustGit(t, evil, "rev-parse", "HEAD"))
			mustGit(t, wt.Path, "update-index", "--add", "--cacheinfo", "160000,"+head+",sm")
			mustGit(t, wt.Path, "commit", "-q", "-m", "gitlink")
			sm := filepath.Join(wt.Path, "sm")
			if err := os.MkdirAll(sm, 0o750); err != nil {
				t.Fatal(err)
			}
			return "printf 'x\\n' >'" + sm + "/tracked'; touch -t 203001010000 '" + sm + "/tracked'; echo 'gitdir: " + evil + "/.git' >'" + sm + "/.git'"
		},
		"the worktree's .git swapped after git validated it": func(t *testing.T, wt Worktree, evil string) string {
			return "echo 'gitdir: " + evil + "/.git' >'" + wt.Path + "/.git'"
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			marker := filepath.Join(t.TempDir(), "filter-ran")
			evil := filterRepo(t, marker)
			top := gitRepo(t)
			writeFile(t, filepath.Join(top, "tracked"), "x\n")
			mustGit(t, top, "add", "tracked")
			mustGit(t, top, "commit", "-q", "-m", "tracked")
			wt, err := AddWorktree(ctx, fexec.OSRunner{}, top, "w", "feat", baseOf(t, top))
			if err != nil {
				t.Fatal(err)
			}
			swap := stage(t, wt, evil)
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(wt.Path, "tracked"), later, later); err != nil {
				t.Fatal(err)
			}
			run := newSwapBeforeChildStatus(t, swap)
			err = RemoveWorktree(ctx, run, top, wt.Path)
			if !run.swapped() {
				t.Fatalf("nothing was swapped in, so this tests nothing (RemoveWorktree: %v)", err)
			}
			if _, serr := os.Stat(marker); serr == nil {
				t.Error("a filter driver of the swapped-in repository ran")
			}
			if err == nil {
				t.Error("RemoveWorktree succeeded")
			} else if !errors.Is(err, ErrUnsafeWorktreeRoot) || !strings.Contains(err.Error(), "another repository appeared") {
				t.Errorf("RemoveWorktree error = %v, want git's refusal of the repository", err)
			}
			if _, serr := os.Stat(filepath.Join(wt.Path, "tracked")); serr != nil {
				t.Errorf("the worktree was not kept: %v", serr)
			}
		})
	}
}

// The repositories the remove belongs in still work: a path holding every
// character the config quotes or git's pattern would expand, a top that is
// itself a linked worktree, and a worktree already gone from disk.
func TestRemoveWorktreeRunsInItsOwnRepositories(t *testing.T) {
	ctx, run := context.Background(), fexec.OSRunner{}
	oddRepo := func(t *testing.T) string {
		t.Helper()
		gitRepo(t) // the git environment
		dir := filepath.Join(t.TempDir(), `a=b [x] *? "q" \ #;`)
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		mustGit(t, dir, "init", "-q", "-b", "main")
		mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
		top, err := RepoTop(ctx, run, dir)
		if err != nil {
			t.Fatal(err)
		}
		return top
	}
	for name, c := range map[string]struct {
		top  func(t *testing.T) string
		gone bool
	}{
		"a path of special characters": {top: oddRepo},
		"a top that is a linked worktree": {top: func(t *testing.T) string {
			linked := filepath.Join(oddRepo(t), "linked")
			mustGit(t, filepath.Dir(linked), "worktree", "add", "-q", linked)
			return linked
		}},
		"a worktree gone from disk": {top: oddRepo, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			top := c.top(t)
			wt, err := AddWorktree(ctx, run, top, "w", "feat", baseOf(t, top))
			if err != nil {
				t.Fatal(err)
			}
			if c.gone {
				if err := os.RemoveAll(wt.Path); err != nil {
					t.Fatal(err)
				}
			}
			if err := RemoveWorktree(ctx, run, top, wt.Path); err != nil {
				t.Fatalf("RemoveWorktree: %v", err)
			}
			if _, err := os.Lstat(wt.Path); !os.IsNotExist(err) {
				t.Errorf("the worktree is still there: %v", err)
			}
			if list := mustGit(t, top, "worktree", "list", "--porcelain"); strings.Contains(list, wt.Path+"\n") {
				t.Errorf("git still lists the worktree:\n%s", list)
			}
		})
	}
}

// A config file that cannot name the git dir is refused, not written wrong.
func TestConfineArgsRefusesAnUnnameableGitDir(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	for _, dir := range []string{"/r\n[filter \"x\"]", "relative/.git", ""} {
		if _, _, err := confineArgs(dir); err == nil {
			t.Errorf("confineArgs(%q) was not refused", dir)
		}
	}
	if left, err := os.ReadDir(filepath.Join(state, "forgectl", "git-confine")); err != nil || len(left) != 0 {
		t.Errorf("config files left behind: %v, %v", left, err)
	}
}

// The config git obeys is never in TMPDIR, which a sandboxed worker can often
// write: one that raced it there could name programs for git to run.
func TestConfineArgsKeepsItsConfigOutOfTMPDIR(t *testing.T) {
	state, tmp := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("TMPDIR", tmp)
	args, cleanup, err := confineArgs("/r/.git")
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Errorf("TMPDIR holds %v, %v", left, err)
	}
	if last := args[len(args)-1]; !strings.HasPrefix(last, "include.path="+filepath.Join(state, "forgectl", "git-confine")) {
		t.Errorf("config included from %q", last)
	}
	cleanup()
	if left, err := os.ReadDir(filepath.Join(state, "forgectl", "git-confine")); err != nil || len(left) != 0 {
		t.Errorf("config files left behind: %v, %v", left, err)
	}
}

// Any other refusal keeps git's own reason: the argv in the error always
// names the config key, so only git's stderr says which refusal it was.
func TestRemoveWorktreeKeepsGitsReasonForAnOrdinaryRefusal(t *testing.T) {
	ctx, run := context.Background(), fexec.OSRunner{}
	top := gitRepo(t)
	wt, err := AddWorktree(ctx, run, top, "w", "feat", baseOf(t, top))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(wt.Path, "late"), "x\n")
	err = RemoveWorktree(ctx, run, top, wt.Path)
	if err == nil || errors.Is(err, ErrUnsafeWorktreeRoot) || !strings.Contains(err.Error(), "modified or untracked files") {
		t.Fatalf("RemoveWorktree error = %v, want git's own reason", err)
	}
}
