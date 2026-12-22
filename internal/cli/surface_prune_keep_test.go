//go:build unix

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
)

// TestSurfacePruneKeepsARowUnlessItsWorktreeIsProvenGone runs the whole
// command against a real repository: a ledger row is the only note of where a
// worker's worktree is.
func TestSurfacePruneKeepsARowUnlessItsWorktreeIsProvenGone(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("HC_SESSION", "")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		full := append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := (exec.OSRunner{}).Run(t.Context(), "git", full...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "base")

	old := time.Now().Add(-pruneAge - time.Hour)
	unmounted := filepath.Join(t.TempDir(), "unmounted", "repo")
	seed := func(repo, name string, dated bool, fill func(*worker.Row)) {
		t.Helper()
		led, err := worker.Open(repo, pruneSession)
		if err != nil {
			t.Fatal(err)
		}
		if err := led.Begin(worker.Row{Name: name, Branch: "worker/" + name}); err != nil {
			t.Fatal(err)
		}
		if err := led.Update(name, func(r *worker.Row) {
			r.Stage, r.StartedAt = worker.StageClosed, old
			if dated {
				r.ClosedAt = &old
			}
			fill(r)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A failed launch leaves no terminal, so only the worktree decides.
	failed := func(r *worker.Row) { r.Failure = "the launch failed" }
	recorded := func(path string) func(*worker.Row) {
		return func(r *worker.Row) { failed(r); r.Worktree = path }
	}
	for name, dated := range map[string]bool{"there-dated": true, "there-undated": false} {
		if err := os.MkdirAll(worker.WorktreePath(repo, name), 0o700); err != nil {
			t.Fatal(err)
		}
		seed(repo, name, dated, failed)
	}
	seed(repo, "gone-dated", true, failed)
	seed(repo, "gone-undated", false, failed)
	// Its launch never recorded an end, so a terminal may still run.
	seed(repo, "unfinished", true, func(r *worker.Row) { r.Worktree = worker.WorktreePath(repo, "unfinished") })
	listed := worker.WorktreePath(repo, "listed")
	git("worktree", "add", "-q", "-b", "worker/listed", listed)
	if err := os.RemoveAll(listed); err != nil {
		t.Fatal(err)
	}
	seed(repo, "listed", true, recorded(listed))
	seed(unmounted, "unmounted", true, recorded(worker.WorktreePath(unmounted, "unmounted")))

	var out, errOut bytes.Buffer
	cmd := newSurfacePruneCmd(module.Deps{Runner: exec.OSRunner{}})
	cmd.SetArgs(nil)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("prune: %v\n%s", err, errOut.String())
	}
	var left []string
	for _, r := range []string{repo, unmounted} {
		led, err := worker.Open(r, pruneSession)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := led.Rows()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			left = append(left, row.Name)
		}
	}
	slices.Sort(left)
	if got, want := strings.Join(left, ","), "listed,there-dated,there-undated,unfinished,unmounted"; got != want {
		t.Errorf("ledger rows left %s, want %s\n%s", got, want, out.String())
	}
	for _, want := range []string{
		"git still lists it",
		"the ledger's repository directory",
		"its launch never finished",
		"forgectl surface forget unfinished --repo \"" + repo + "\"",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output does not say %q:\n%s", want, out.String())
		}
	}
}
