package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fexec "github.com/cameronsjo/forgectl/internal/exec"
)

// git runs a git command in dir with a fixed identity, failing the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.email=test@example.com",
		"-c", "user.name=Test",
		"-c", "commit.gpgsign=false",
		"-C", dir,
	}, args...)
	out, err := exec.CommandContext(context.Background(), "git", full...).CombinedOutput() //nolint:gosec // fixed git args in a test
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// initSyncRepo makes a work repo tracking a bare "origin", returns the work dir,
// the bare dir, and the path of a tracked defaults file inside the work repo.
func initSyncRepo(t *testing.T) (work, bare, source string) {
	t.Helper()
	root := t.TempDir()
	work = filepath.Join(root, "work")
	bare = filepath.Join(root, "remote.git")
	if err := os.MkdirAll(work, 0o750); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-b", "main", "--bare", bare)
	git(t, work, "init", "-b", "main")
	// Persist a repo-local identity so forgectl's own `git commit` (which runs
	// without -c flags) has an author even where the test env has no global one.
	git(t, work, "config", "user.email", "test@example.com")
	git(t, work, "config", "user.name", "Test")
	git(t, work, "config", "commit.gpgsign", "false")
	git(t, work, "remote", "add", "origin", bare)

	source = filepath.Join(work, "forge", "launch-defaults.toml")
	if err := os.MkdirAll(filepath.Dir(source), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("# forgectl launch defaults\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-m", "seed")
	git(t, work, "push", "-u", "origin", "main")
	return work, bare, source
}

func TestPushDefaultsSource_CommitsAndPushesOnlyTheFile(t *testing.T) {
	work, bare, source := initSyncRepo(t)

	// A second tracked file with an unrelated uncommitted change must NOT be
	// swept into forgectl's commit.
	other := filepath.Join(work, "other.txt")
	if err := os.WriteFile(other, []byte("local work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "other.txt")
	git(t, work, "commit", "-m", "add other")
	if err := os.WriteFile(other, []byte("local work, edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate the mirror having written a new default.
	if err := os.WriteFile(source, []byte("[launch.defaults]\neffort = \"high\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err != nil {
		t.Fatalf("sync failed: %v", oc.err)
	}
	if !oc.pushed || !oc.committed {
		t.Fatalf("expected committed+pushed, got %+v", oc)
	}

	// The bare remote's main advanced with forgectl's commit.
	if subj := git(t, bare, "log", "-1", "--format=%s", "main"); subj != "forgectl: sync launch defaults" {
		t.Errorf("remote tip subject = %q, want forgectl commit", subj)
	}
	// The unrelated edit stayed out of the commit (still modified in the tree).
	if st := git(t, work, "status", "--porcelain", "other.txt"); !strings.Contains(st, "other.txt") {
		t.Errorf("unrelated change should remain uncommitted, status: %q", st)
	}
}

func TestPushDefaultsSource_NoChangeIsNoop(t *testing.T) {
	_, _, source := initSyncRepo(t)
	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err != nil {
		t.Fatalf("unexpected error: %v", oc.err)
	}
	if !oc.noChange {
		t.Errorf("expected noChange with nothing to commit, got %+v", oc)
	}
}

func TestPushDefaultsSource_NotARepo(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "launch-defaults.toml")
	if err := os.WriteFile(source, []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oc := pushDefaultsSource(context.Background(), fexec.OSRunner{}, source)
	if oc.err == nil {
		t.Errorf("expected an error outside a git repo, got %+v", oc)
	}
	if oc.committed || oc.pushed {
		t.Errorf("nothing should be committed or pushed outside a repo: %+v", oc)
	}
}
