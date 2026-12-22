package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	internalexec "github.com/cameronsjo/forgectl/internal/exec"
	netpkg "github.com/cameronsjo/forgectl/internal/net"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// errHostTooOld is a host check that refuses.
var errHostTooOld = errors.New("the review host is too old")

// refusingHost is a host whose check fails.
func refusingHost() *reviewLedger {
	l := newReviewLedger()
	l.checkErr = errHostTooOld
	return l
}

func assertNoReviewMutationCalls(t *testing.T, ledger *reviewLedger, calls []internalexec.Call) {
	t.Helper()
	if names := ledger.startedNames(); len(names) != 0 {
		t.Errorf("reviews started before the host check refused: %v", names)
	}
	for _, call := range calls {
		if call.Name == "git" || (call.Name == "gh" && len(call.Args) > 1 && call.Args[0] == "pr" && call.Args[1] == "view") {
			t.Errorf("review mutation reached before capability refusal: %s %v", call.Name, call.Args)
		}
	}
}

func TestPrRemoteDispatchCapabilityRefusesBeforePrepare(t *testing.T) {
	ledger, fake := refusingHost(), prepareRunner()
	client := ledger.client(t, fake)
	netClient := netpkg.New(fake)
	cmd := newPrCmdForClient(config.Config{}, client, netClient, filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"cameronsjo/forgectl#42"})
	err := cmd.ExecuteContext(context.Background())
	if !errors.Is(err, errHostTooOld) {
		t.Fatalf("error = %v, want the host check to refuse", err)
	}
	assertNoReviewMutationCalls(t, ledger, fake.Calls)
}

func TestPrLocalDispatchCapabilityRefusesBeforePrepareEvenNoVerify(t *testing.T) {
	ledger, fake := refusingHost(), prepareRunner()
	client := ledger.client(t, fake)
	cmd := newPrLocalCmd(client, config.Config{})
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--no-verify"})
	err := cmd.ExecuteContext(context.Background())
	if !errors.Is(err, errHostTooOld) {
		t.Fatalf("error = %v, want the host check to refuse", err)
	}
	assertNoReviewMutationCalls(t, ledger, fake.Calls)
}

func TestLaunchPickedDispatchCapabilityRefusesBeforePrepareEvenNoVerify(t *testing.T) {
	ledger, fake := refusingHost(), prepareRunner()
	client := ledger.client(t, fake)
	cmd, _, _ := newTestCmd()
	store := pr.LoadReviewed(filepath.Join(t.TempDir(), "reviewed.json"))
	err := launchPicked(context.Background(), client, config.Config{}, cmd,
		[]pr.PR{{Ref: pr.Ref{Owner: "cameronsjo", Repo: "forgectl", Number: 42}}}, store, true)
	if !errors.Is(err, errHostTooOld) {
		t.Fatalf("error = %v, want the host check to refuse", err)
	}
	assertNoReviewMutationCalls(t, ledger, fake.Calls)
}
