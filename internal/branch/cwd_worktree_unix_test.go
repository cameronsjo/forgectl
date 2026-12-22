//go:build unix

package branch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// ghStubRunner runs git for real and answers gh with canned PR lists.
type ghStubRunner struct {
	exec.OSRunner
	merged string
}

func (r ghStubRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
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

// TestEnumerate_BlocksTheWorktreeItRunsIn: run from inside a merged
// branch's linked worktree (here, a subdirectory of it), Enumerate blocks
// that branch, so --apply never removes its own working directory, while
// another merged worktree branch stays safe to delete (#1688).
// Mutation: drop the current-worktree check in Classify: feat/a classifies
// safe-to-delete.
func TestEnumerate_BlocksTheWorktreeItRunsIn(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitenvtest.Git(t, dir, "init", "-q", "-b", "main")
	gitenvtest.Git(t, dir, "add", ".")
	gitenvtest.Git(t, dir, "commit", "-q", "-m", "base")
	var merged []string
	for _, b := range []string{"feat/a", "feat/b"} {
		wt := filepath.Join(root, strings.ReplaceAll(b, "/", "-"))
		gitenvtest.Git(t, dir, "worktree", "add", "-q", "-b", b, "--", wt)
		gitenvtest.Git(t, wt, "commit", "-q", "--allow-empty", "-m", b)
		tip := strings.TrimSpace(gitenvtest.Git(t, wt, "rev-parse", "HEAD"))
		merged = append(merged, `{"number":1,"headRefName":"`+b+`","headRefOid":"`+tip+`"}`)
	}
	sub := filepath.Join(root, "feat-a", "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)

	run := ghStubRunner{merged: "[" + strings.Join(merged, ",") + "]"}
	report, err := New(run).Enumerate(context.Background(), EnumerateOptions{Local: true})
	if err != nil {
		t.Fatalf("Enumerate: %v", err)
	}
	if g, _ := groupOf(t, report, "feat/b"); g != SafeToDelete {
		t.Fatalf("feat/b (another worktree) = %v, want safe-to-delete; the fixture cannot tell the two apart", g)
	}
	if g, _ := groupOf(t, report, "feat/a"); g != Blocked {
		t.Errorf("feat/a, checked out where forgectl runs, = %v, want blocked", g)
	}
}
