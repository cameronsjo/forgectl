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

// TestBranchCmd_ApplyRefusedWhenOpenPRListingFails (#1690): feat/x is
// server-confirmed merged, but `gh pr list --state open` failed, so nothing
// says whether an open PR still uses it. --apply must refuse before any
// delete instead of pruning without the open-PR gate.
func TestBranchCmd_ApplyRefusedWhenOpenPRListingFails(t *testing.T) {
	const tip = "2222222222222222222222222222222222222222"
	runner := &exec.FakeRunner{
		RunFunc: func(name string, args []string) (string, error) {
			args = gitenvtest.Strip(args)
			has := func(want string) bool {
				for _, a := range args {
					if a == want {
						return true
					}
				}
				return false
			}
			switch {
			case name == "git" && len(args) > 0 && args[0] == "for-each-ref" && has("refs/heads"):
				return "feat/x\t\t\t" + tip + "\n", nil
			case name == "gh" && has("open"):
				return "", &exec.CommandError{Name: name, Args: args, ExitCode: 1, Err: errors.New("exit status 1")}
			case name == "gh" && has("merged"):
				return `[{"number":3,"headRefName":"feat/x","headRefOid":"` + tip + `"}]`, nil
			}
			return "", nil
		},
	}
	cmd := newBranchCmdForClient(branchpkg.New(runner, branchpkg.WithDefaultBranch("main")), theme.Theme{})
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--local", "--apply"})
	err := cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "open-PR listing failed") {
		t.Fatalf("error = %v, want a refusal naming the failed open-PR listing", err)
	}
	if !strings.Contains(out.String(), "feat/x") {
		t.Errorf("the report should still be printed before the refusal, got %q", out.String())
	}
	for _, call := range runner.Calls {
		args := gitenvtest.Strip(call.Args)
		if call.Name == "git" && len(args) > 0 && (args[0] == "branch" && len(args) > 1 && args[1] == "-D" || args[0] == "push" || args[0] == "worktree" && len(args) > 1 && args[1] == "remove") {
			t.Fatalf("a delete ran despite the failed open-PR listing: %v", args)
		}
	}
}
