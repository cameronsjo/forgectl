//go:build unix

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/module"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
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

// TestCheckWorkerFolderTrust_PiWorktreeParentSkills: pi walks up for
// .agents/skills from the worktree, <repo>/.claude/worktrees/<name>, so one
// in .claude/worktrees or .claude makes pi ask there although the root and
// its parents hold none.
func TestCheckWorkerFolderTrust_PiWorktreeParentSkills(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	pi := config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "pi", PiBinaryPath: stubHarnessBinary(t)}}
	run := exec.OSRunner{}
	for _, under := range []string{".claude", filepath.Join(".claude", "worktrees")} {
		t.Run(under, func(t *testing.T) {
			top := dryRunRepo(t)
			if err := checkWorkerFolderTrust(t.Context(), run, pi, top, workerSpec{name: "w", branch: "fresh"}, nil, nil); err != nil {
				t.Fatalf("no resources yet: %v", err)
			}
			writePiFile(t, filepath.Join(top, under, ".agents", "skills"), "SKILL.md", "")
			if err := checkWorkerFolderTrust(t.Context(), run, pi, top, workerSpec{name: "w", branch: "fresh"}, nil, nil); !errors.Is(err, errUntrustedFolder) {
				t.Errorf("a .agents/skills under %s: err = %v, want errUntrustedFolder", under, err)
			}
			// A plain launch at the root does not walk through .claude.
			if err := checkSurfaceFolderTrust(t.Context(), run, "pi", top, nil); err != nil {
				t.Errorf("plain launch at the root: %v", err)
			}
		})
	}
}

// TestRunWorkerSteps_PiBaseRecheckRefusal: the base a new branch starts from
// is read only inside the worktree step, and the pi trust re-check that
// follows it refuses before `git worktree add`. The pending row is then
// failed, naming the refusal, and no worktree or branch exists.
func TestRunWorkerSteps_PiBaseRecheckRefusal(t *testing.T) {
	top := dryRunRepo(t)
	// No origin, so the base is this checkout's HEAD, which tracks a
	// resource pi asks about. The preflight that would catch HEAD is not run:
	// this pins the re-check alone.
	writePiFile(t, filepath.Join(top, ".pi"), "settings.json", "{}")
	gitIn(t, top, "add", ".pi/settings.json")
	gitIn(t, top, "commit", "-q", "-m", "pi")
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	led := testWorkerLedger(t)
	deps := module.Deps{
		Cfg:    config.Config{Launch: config.LaunchConfig{Defaults: config.LaunchDefaults{Harness: "pi", PiBinaryPath: stubHarnessBinary(t)}}},
		Runner: exec.OSRunner{},
	}
	spec := workerSpec{name: "w1", branch: "fresh"}
	steps := workerSetup{top: top, led: led}.steps(deps, spec, "", nil, io.Discard)
	steps.identify = func(context.Context) (repoIdentity, error) { return repoIdentity{}, nil }
	steps.launch = func(context.Context, launch.Invocation) (backend.Ref, error) {
		t.Fatal("the launch step ran after a trust refusal")
		return backend.Ref{}, nil
	}

	_, err := runWorkerSteps(t.Context(), led, spec.name, spec.branch, steps)
	if !errors.Is(err, errUntrustedFolder) {
		t.Fatalf("err = %v, want errUntrustedFolder", err)
	}
	row := onlyRow(t, led)
	if row.Stage != worker.StageFailed || row.Worktree != "" || !strings.Contains(row.Failure, "has not trusted this folder") {
		t.Errorf("row = %+v, want failed with no worktree, naming the trust refusal", row)
	}
	if _, err := os.Lstat(worker.WorktreePath(top, spec.name)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the worktree path exists: %v", err)
	}
	if got := gitIn(t, top, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("git lists another worktree:\n%s", got)
	}
	if got := gitIn(t, top, "branch", "--list", spec.branch); strings.TrimSpace(got) != "" {
		t.Errorf("branch %s was created", spec.branch)
	}
}
