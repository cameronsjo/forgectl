//go:build unix

package clean

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// gitCmd runs real git in dir for a fixture, isolated from the user's config.
func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := osexec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // G204: git with fixture arguments this test chose
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A clean tree that commits vendor/ keeps it: a target holding tracked files
// is source, not a reclaimable build output (forgectl#1691). An untracked,
// gitignored node_modules in the same project is still reclaimed.
//
// Mutation: drop the tracked-files check from ApplyReport: vendor/ is deleted.
func TestClean_TrackedTargetSkipped(t *testing.T) {
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	statusErrors = map[string]error{}
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	vendor := filepath.Join(proj, "vendor")
	nm := filepath.Join(proj, "node_modules")
	mustWriteFile(t, filepath.Join(vendor, "patches.md"), 10)
	mustWriteFile(t, filepath.Join(nm, "leaf.js"), 100)
	if err := os.WriteFile(filepath.Join(proj, ".gitignore"), []byte("node_modules/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, proj, "init", "-q")
	gitCmd(t, proj, "add", ".")
	gitCmd(t, proj, "commit", "-q", "-m", "init")

	result, err := New(exec.OSRunner{}, WithRoot(root)).Clean(context.Background(), CleanOptions{Apply: true, Force: true})
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vendor, "patches.md")); err != nil {
		t.Errorf("tracked vendor/ was deleted: %v", err)
	}
	if _, err := os.Stat(nm); !os.IsNotExist(err) {
		t.Errorf("untracked node_modules should be reclaimed, stat err = %v", err)
	}
	var sawSkip bool
	for _, it := range result.Items {
		if filepath.Base(it.Path) == "vendor" {
			sawSkip = it.Skipped && it.SkipReason == trackedSkipReason
		}
	}
	if !sawSkip {
		t.Errorf("vendor/ not reported skipped with the tracked reason: %+v", result.Items)
	}
}

type countingOSRunner struct {
	exec.OSRunner
	lsFiles  atomic.Int32
	totalGit atomic.Int32
}

func (r *countingOSRunner) count(name string, args []string) {
	if name != "git" {
		return
	}
	r.totalGit.Add(1)
	if !gitenvtest.FilterListing(args) && slices.Contains(gitenvtest.Strip(args), "ls-files") {
		r.lsFiles.Add(1)
	}
}

func (r *countingOSRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	r.count(name, args)
	return r.OSRunner.Run(ctx, name, args...)
}

func (r *countingOSRunner) RunWithEnv(ctx context.Context, env map[string]string, name string, args ...string) (string, error) {
	r.count(name, args)
	return r.OSRunner.RunWithEnv(ctx, env, name, args...)
}

func (r *countingOSRunner) RunWithEnvFiltered(ctx context.Context, env map[string]string, unset []string, name string, args ...string) (string, error) {
	r.count(name, args)
	return r.OSRunner.RunWithEnvFiltered(ctx, env, unset, name, args...)
}

func TestClean_ListsTrackedFilesOncePerProjectRoot(t *testing.T) {
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	statusErrors = map[string]error{}
	root := t.TempDir()

	// proj1 has 5 matched targets: tracked vendor/ + 4 untracked targets.
	proj1 := filepath.Join(root, "proj1")
	mustWriteFile(t, filepath.Join(proj1, "vendor", "keep.go"), 20)
	mustWriteFile(t, filepath.Join(proj1, "node_modules", "leaf.js"), 100)
	for _, sub := range []string{"a", "b", "c"} {
		mustWriteFile(t, filepath.Join(proj1, "pkg", sub, "__pycache__", "mod.pyc"), 30)
	}
	if err := os.WriteFile(filepath.Join(proj1, ".gitignore"), []byte("node_modules/\n__pycache__/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, proj1, "init", "-q")
	gitCmd(t, proj1, "add", ".")
	gitCmd(t, proj1, "commit", "-q", "-m", "init")

	// proj2 tracks vendor-extra/ (not a target, but shares a string prefix with
	// vendor) and has an untracked vendor/ target that must still be reclaimed.
	proj2 := filepath.Join(root, "proj2")
	mustWriteFile(t, filepath.Join(proj2, "vendor-extra", "keep.txt"), 15)
	mustWriteFile(t, filepath.Join(proj2, "vendor", "generated.txt"), 40)
	if err := os.WriteFile(filepath.Join(proj2, ".gitignore"), []byte("/vendor/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, proj2, "init", "-q")
	gitCmd(t, proj2, "add", ".")
	gitCmd(t, proj2, "commit", "-q", "-m", "init")

	runner := &countingOSRunner{}
	res, err := New(runner, WithRoot(root)).Clean(context.Background(), CleanOptions{Apply: true})
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if got := runner.lsFiles.Load(); got != 2 {
		t.Fatalf("tracked-file git ls-files ran %d time(s) across 6 targets in 2 repos, want 2 (1 per ProjectRoot)", got)
	}
	if got := runner.totalGit.Load(); got != 8 {
		t.Fatalf("total git invocations = %d across 6 targets in 2 repos, want 8 (4 per ProjectRoot)", got)
	}
	if res.TotalReclaimed != 100+3*30+40 {
		t.Errorf("TotalReclaimed = %d, want %d", res.TotalReclaimed, 100+3*30+40)
	}
	if _, err := os.Stat(filepath.Join(proj1, "vendor", "keep.go")); err != nil {
		t.Errorf("proj1 tracked vendor/ must survive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj2, "vendor")); !os.IsNotExist(err) {
		t.Errorf("proj2 untracked vendor/ must be deleted despite tracked vendor-extra/, stat err = %v", err)
	}
}

func TestHasTrackedPath_PrefixAndLiteralBoundaries(t *testing.T) {
	files := []string{"dist[1]/bundle.js", "pkg/sub/file.py", "submodule", "vendor-extra/a.go"}
	slices.Sort(files)

	for path, want := range map[string]bool{
		"submodule":    true,  // exact entry (e.g. gitlink)
		"pkg/sub":      true,  // directory ancestor
		"dist[1]":      true,  // literal glob metacharacters match themselves
		"dist1":        false, // glob metacharacters do NOT match '1'
		"vendor":       false, // prefix without '/' boundary must not match vendor-extra
		"vendor-extra": true,
		"pkg/su":       false,
	} {
		if got := hasTrackedPath(files, path); got != want {
			t.Errorf("hasTrackedPath(%q) = %v, want %v", path, got, want)
		}
	}
}
