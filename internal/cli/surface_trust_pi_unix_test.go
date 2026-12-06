//go:build unix

package cli

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
)

// TestPiRefsHaveResources: a resource tracked only by a branch counts for
// that branch, and a ref that does not resolve says nothing.
func TestPiRefsHaveResources(t *testing.T) {
	top := dryRunRepo(t)
	gitIn(t, top, "checkout", "-q", "-b", "with-pi")
	writePiFile(t, filepath.Join(top, ".pi"), "settings.json", "{}")
	gitIn(t, top, "add", ".pi/settings.json")
	gitIn(t, top, "commit", "-q", "-m", "pi")
	gitIn(t, top, "update-ref", "refs/remotes/origin/remote-only", "with-pi")
	gitIn(t, top, "checkout", "-q", "main")
	run := exec.OSRunner{}
	if !piRefsHaveResources(t.Context(), run, top, piWorkerRefs("with-pi")...) {
		t.Error("a branch tracking .pi/settings.json has none")
	}
	if !piRefsHaveResources(t.Context(), run, top, piWorkerRefs("remote-only")...) {
		t.Error("a branch only on origin tracking .pi/settings.json has none")
	}
	if piRefsHaveResources(t.Context(), run, top, piWorkerRefs("main")...) {
		t.Error("main, which tracks no .pi, has some")
	}
	if piRefsHaveResources(t.Context(), run, top, piWorkerRefs("nosuch")...) {
		t.Error("a missing branch has some")
	}
}

// TestCheckWorkerFolderTrust_PiBranchResources is the worktree half of
// forgectl#1585: the root's working tree holds no pi resources, but the
// worker's existing branch tracks some, so pi would ask in the worktree.
func TestCheckWorkerFolderTrust_PiBranchResources(t *testing.T) {
	top := dryRunRepo(t)
	gitIn(t, top, "checkout", "-q", "-b", "with-pi")
	writePiFile(t, filepath.Join(top, ".pi", "extensions"), "x.ts", "")
	gitIn(t, top, "add", ".pi")
	gitIn(t, top, "commit", "-q", "-m", "pi")
	gitIn(t, top, "checkout", "-q", "main")
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	pi := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "pi", PiBinaryPath: stubHarnessBinary(t)}}
	run := exec.OSRunner{}
	if err := checkWorkerFolderTrust(t.Context(), run, pi, top, workerSpec{name: "w", branch: "with-pi"}, nil, nil); !errors.Is(err, errUntrustedFolder) {
		t.Errorf("branch with pi resources: err = %v, want errUntrustedFolder", err)
	}
	if err := checkWorkerFolderTrust(t.Context(), run, pi, top, workerSpec{name: "w", branch: "fresh"}, nil, nil); err != nil {
		t.Errorf("a new branch from a tree with none: %v", err)
	}
	// A new branch's base, read from GitHub after the preflight, can track
	// resources no local ref does; the launch re-checks with it.
	base := gitIn(t, top, "rev-parse", "with-pi")
	gitIn(t, top, "branch", "-q", "-D", "with-pi")
	if err := checkWorkerFolderTrust(t.Context(), run, pi, top, workerSpec{name: "w", branch: "fresh"}, nil, nil, base); !errors.Is(err, errUntrustedFolder) {
		t.Errorf("a base commit with pi resources: err = %v, want errUntrustedFolder", err)
	}
}
