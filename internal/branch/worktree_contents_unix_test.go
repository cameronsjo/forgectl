//go:build unix

package branch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// mergedPRRunner runs git for real and answers gh: every open-PR list is
// empty, and the merged list is merged.
type mergedPRRunner struct {
	exec.OSRunner
	merged string
}

func (r mergedPRRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name != "gh" {
		return r.OSRunner.Run(ctx, name, args...)
	}
	for _, a := range args {
		if a == "merged" {
			return r.merged, nil
		}
	}
	return "[]", nil
}

// mergedWorktree is a repository at dir whose branch "feat", merged on the
// server, is checked out in the linked worktree wt. .gitignore ignores .env
// and tracks conf.txt. The process runs in dir.
func mergedWorktree(t *testing.T) (dir, wt string, run mergedPRRunner) {
	t.Helper()
	root := t.TempDir()
	dir, wt = filepath.Join(root, "repo"), filepath.Join(root, "wt")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".gitignore": ".env\n", "conf.txt": "base\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitenvtest.Git(t, dir, "init", "-q", "-b", "main")
	gitenvtest.Git(t, dir, "add", ".")
	gitenvtest.Git(t, dir, "commit", "-q", "-m", "base")
	gitenvtest.Git(t, dir, "worktree", "add", "-q", "-b", "feat", "--", wt)
	gitenvtest.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "feat")
	tip := gitenvtest.Git(t, wt, "rev-parse", "HEAD")
	t.Chdir(dir)
	return dir, wt, mergedPRRunner{merged: `[{"number":1,"headRefName":"feat","headRefOid":"` + tip + `"}]`}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEnumerate_WorktreeHoldingFilesGitWouldDeleteNeedsAttention: a merged
// branch whose worktree holds a file git worktree remove deletes without
// asking (an ignored one; an untracked one under
// status.showUntrackedFiles=no; an edit to a skip-worktree file) is
// needs-attention, never safe to delete (#1685). A clean worktree stays
// safe to delete, so the check is what moved it.
// Mutation: drop the worktree inspection from Enumerate, or the
// --ignored / --untracked-files=all flags, or the hidden-edit check: the
// matching case classifies safe-to-delete.
func TestEnumerate_WorktreeHoldingFilesGitWouldDeleteNeedsAttention(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir, wt string)
		want  Group
	}{
		{"clean", func(*testing.T, string, string) {}, SafeToDelete},
		{"ignored .env", func(t *testing.T, _, wt string) { writeFile(t, filepath.Join(wt, ".env"), "TOKEN=x\n") }, NeedsAttention},
		{"untracked, showUntrackedFiles=no", func(t *testing.T, dir, wt string) {
			gitenvtest.Git(t, dir, "config", "status.showUntrackedFiles", "no")
			writeFile(t, filepath.Join(wt, "notes.md"), "notes\n")
		}, NeedsAttention},
		{"skip-worktree edit", func(t *testing.T, _, wt string) {
			gitenvtest.Git(t, wt, "update-index", "--skip-worktree", "conf.txt")
			writeFile(t, filepath.Join(wt, "conf.txt"), "local edit\n")
		}, NeedsAttention},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, wt, run := mergedWorktree(t)
			tc.setup(t, dir, wt)
			report, err := New(run).Enumerate(context.Background(), EnumerateOptions{Local: true})
			if err != nil {
				t.Fatalf("Enumerate: %v", err)
			}
			if g, merged := groupOf(t, report, "feat"); g != tc.want || !merged {
				t.Errorf("feat = %v (merged %v), want %v", g, merged, tc.want)
			}
		})
	}
}

// TestPrune_RefusesAWorktreeThatGainedAnIgnoredFile: a file that appears
// in the worktree between Enumerate and the confirmed prune still keeps it.
// deleteLocal checks again right before the remove, and neither the
// worktree, the file nor the branch is deleted (#1685).
// Mutation: drop the check from deleteLocal: .env is deleted.
func TestPrune_RefusesAWorktreeThatGainedAnIgnoredFile(t *testing.T) {
	_, wt, run := mergedWorktree(t)
	c := New(run)
	report, err := c.Enumerate(context.Background(), EnumerateOptions{Local: true})
	if err != nil {
		t.Fatalf("Enumerate: %v", err)
	}
	if len(report.SafeToDelete) != 1 {
		t.Fatalf("want feat safe to delete before the file appears, got %+v", report)
	}
	env := filepath.Join(wt, ".env")
	writeFile(t, env, "TOKEN=x\n")

	results := c.Prune(context.Background(), report.SafeToDelete, PruneOptions{Local: true})
	if len(results) != 1 || results[0].Err == nil || results[0].Deleted {
		t.Fatalf("want a refused prune, got %+v", results)
	}
	if _, err := os.Stat(env); errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the prune deleted the worktree's ignored .env")
	}
	if msg := results[0].Err.Error(); !strings.Contains(msg, "ignored") {
		t.Errorf("error %q does not say why the worktree was kept", msg)
	}
}
