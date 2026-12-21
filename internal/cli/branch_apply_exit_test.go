package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	branchpkg "github.com/cameronsjo/forgectl/internal/branch"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// TestBranchCmd_ApplyFailedDeleteExitsNonZero: a prune whose delete fails
// prints its FAILED line and returns an error, so the exit code is not 0
// (forgectl#1687). Mutation: return nil after printPruneResults: the
// command succeeds.
func TestBranchCmd_ApplyFailedDeleteExitsNonZero(t *testing.T) {
	const tip = "2222222222222222222222222222222222222222"
	runner := &exec.FakeRunner{RunFunc: gitenvtest.NoFilters(func(name string, args []string) (string, error) {
		args = gitenvtest.Strip(args)
		switch {
		case name == "git" && len(args) > 1 && args[0] == "for-each-ref" && args[len(args)-1] == "refs/heads":
			return "feat/x\t\t\t" + tip + "\n", nil
		case name == "git" && len(args) > 1 && args[0] == "branch" && args[1] == "-D":
			return "", errors.New("fatal: cannot delete")
		case name == "gh" && len(args) > 3 && args[2] == "--state" && args[3] == "merged":
			return `[{"number":7,"headRefName":"feat/x","headRefOid":"` + tip + `"}]`, nil
		case name == "gh":
			return "[]", nil
		}
		return "", nil
	})}
	withConfirmFn(t, func(string) (bool, error) { return true, nil })

	cmd := newBranchCmdForClient(branchpkg.New(runner), theme.Theme{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--apply", "--local"})
	err := cmd.ExecuteContext(context.Background())
	if !strings.Contains(out.String(), "FAILED") {
		t.Fatalf("the fixture's delete did not fail; output:\n%s", out.String())
	}
	if err == nil {
		t.Fatalf("branch --apply exited 0 after a failed delete; output:\n%s", out.String())
	}
}
