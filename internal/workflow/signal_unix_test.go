//go:build unix

package workflow

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// signalHelperEnv names the directory the helper run below works in. Set, the
// test binary runs TestSignalHelper as a workflow that blocks after its
// worktree step.
const signalHelperEnv = "FORGECTL_WORKFLOW_SIGNAL_HELPER"

// TestSignalHelper is not a test on its own: TestRun_SignalRemovesSandbox
// re-runs this binary with signalHelperEnv set. It runs worktree (git faked,
// the sandbox real under $TMPDIR) and then a step that writes a ready file and
// blocks until the signal ends the process.
func TestSignalHelper(t *testing.T) {
	dir := os.Getenv(signalHelperEnv)
	if dir == "" {
		t.Skip("helper for TestRun_SignalRemovesSandbox")
	}
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o750); err != nil { //nolint:gosec // G703: a directory the parent test passes
		t.Fatal(err)
	}
	reg, err := NewRegistry(StepRegistry{"block": {Runner: func(context.Context, exec.Runner, *Context, PlanStep) error {
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil { //nolint:gosec // G703: a directory the parent test passes
			return err
		}
		time.Sleep(30 * time.Second)
		return errors.New("the signal never came")
	}}})
	if err != nil {
		t.Fatal(err)
	}
	wf := Workflow{
		DSLVersion: 1,
		Name:       "signal",
		Steps:      []Step{{Uses: "worktree", Repo: repo, Ref: "HEAD"}, {Uses: "block"}},
	}
	plan, err := BuildPlan(wf, nil, reg)
	if err != nil {
		t.Fatal(err)
	}
	fake := &exec.FakeRunner{RunFunc: func(string, []string) (string, error) { return "", nil }}
	err = NewExecutor(fake, reg).Run(context.Background(), plan, NewContext(nil))
	t.Fatalf("Run returned %v; the signal should have ended the process", err)
}

// TestRun_SignalRemovesSandbox: a SIGINT, SIGTERM or SIGHUP during a step
// after worktree removes the sandbox and still ends the process by that
// signal (forgectl#1710).
//
// Mutation: drop the signal guard from Executor.Run: the sandbox survives.
func TestRun_SignalRemovesSandbox(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			tmp := filepath.Join(dir, "tmp")
			if err := os.Mkdir(tmp, 0o750); err != nil {
				t.Fatal(err)
			}
			cmd := osexec.CommandContext(t.Context(), self, "-test.run=^TestSignalHelper$") //nolint:gosec // G204: re-runs this test binary in helper mode
			cmd.Env = append(os.Environ(), signalHelperEnv+"="+dir, "TMPDIR="+tmp)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(20 * time.Second); ; {
				if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					t.Fatal("the helper never reached its blocking step")
				}
				time.Sleep(10 * time.Millisecond)
			}
			left, _ := filepath.Glob(filepath.Join(tmp, "forgectl-workflow-*"))
			if len(left) != 1 {
				t.Fatalf("want the worktree step's one sandbox before the signal, got %v", left)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			var exitErr *osexec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("helper exit = %v; want death by %v", err, sig)
			}
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != sig {
				t.Errorf("helper ended with %v; want death by %v", exitErr, sig)
			}
			if left, _ := filepath.Glob(filepath.Join(tmp, "forgectl-workflow-*")); len(left) != 0 {
				t.Errorf("sandbox left behind after %v: %v", sig, left)
			}
		})
	}
}
