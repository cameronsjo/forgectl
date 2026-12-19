//go:build unix

package clean

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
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
