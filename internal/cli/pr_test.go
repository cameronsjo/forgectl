package cli

// Test plan for pr.go's `forgectl pr <ref>` RunE — the admission cap on the
// single-launch path (forgectl#472, Task 3 of the review-autonomy spine).
//
//   [x] Happy: below the cap, `pr <ref>` reserves then launches — the record
//       lands `active`, not merely `prepared` (positive control)
//   [x] Boundary: at the cap, `pr <ref>` refuses with exit 1 and the
//       message naming max and live; no workspace, no record
//       beyond the pre-existing occupant
//
// These share the ledger-backed tmux double from pr_outcome_test.go
// (remoteReviewCmd's sibling here builds the command directly so a cap seed
// can run before ExecuteContext).

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/cameronsjo/forgectl/internal/config"
	netpkg "github.com/cameronsjo/forgectl/internal/net"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// remoteReviewCmdCapped is remoteReviewCmd (pr_outcome_test.go) with an
// explicit cfg, so a cap test can pass MaxConcurrent without threading a new
// parameter through the shared helper every other row in this package uses.
// It also returns the client, so a test can List() the records the command
// left behind.
func remoteReviewCmdCapped(t *testing.T, l *tmuxLedger, cfg config.Config) (*cobra.Command, *bytes.Buffer, *pr.Client) {
	t.Helper()
	fakeClaudeBin(t)
	reviewTempRoot(t)
	fake := l.runner()
	client := pr.New(fake,
		pr.WithSessionsDir(t.TempDir()),
		pr.WithFindingsDir(t.TempDir()),
		pr.WithTmuxSession(l.session),
		pr.WithDispatchWait(func(context.Context) error { return nil }),
	)
	cmd := newPrCmdForClient(cfg, client, netpkg.New(fake), filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	return cmd, out, client
}

func TestPrRefCmd_BelowCap_ReservesThenLaunchesActive(t *testing.T) {
	ledger := newTmuxLedger("forgectl")
	cmd, out, client := remoteReviewCmdCapped(t, ledger, config.Config{Pr: config.PrConfig{MaxConcurrent: 4}})
	cmd.SetArgs([]string{"cameronsjo/forgectl#42"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out.String(), "prepared clean-room review of cameronsjo/forgectl#42") {
		t.Errorf("stdout = %q, want the success line", out.String())
	}

	summaries, unreadable, err := client.List(context.Background())
	if err != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, err)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries = %+v, want exactly one record", summaries)
	}
	if summaries[0].Phase() != pr.PhaseActive {
		t.Errorf("phase = %q, want %q — reserve (preparing) must complete through prepared to active", summaries[0].Phase(), pr.PhaseActive)
	}
}

func TestPrRefCmd_AtCap_RefusesWithNothingPrepared(t *testing.T) {
	ledger := newTmuxLedger("forgectl")
	ledger.live = append(ledger.live, ledgerWindow{id: "@0", name: "pr-already-running"})
	cmd, out, client := remoteReviewCmdCapped(t, ledger, config.Config{Pr: config.PrConfig{MaxConcurrent: 1}})
	cmd.SetArgs([]string{"cameronsjo/forgectl#42"})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("want an error at the cap, got nil")
	}
	for _, want := range []string{
		"review cap reached (max 1, 1 running) — nothing prepared.",
		"see them:   forgectl pr list",
		"raise it:   [pr] max_concurrent in config.toml",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want line %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "queue") {
		t.Errorf("error = %q, must not offer the removed queue", err.Error())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing printed on refusal", out.String())
	}
	summaries, unreadable, listErr := client.List(context.Background())
	if listErr != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, listErr)
	}
	if len(summaries) != 0 {
		t.Errorf("summaries = %+v, want none — refusal must write no record (the pre-existing live window is not a breadcrumb)", summaries)
	}
}

// --- Fix round on the security review's three Important findings ---
//
//   [x] A pure policy refusal (the agent gate) runs BEFORE Reserve, so it
//       leaves zero records — the promise this command's Long text makes
//   [x] A failure AFTER Reserve (gh errors) parks the reservation in
//       needs-repair with the reason: the slot frees and a retry is admitted

// TestPrRefCmd_CodexOnRemoteRef_RefusesBeforeReserving states the ordering the
// docs promise: a refusal that needs no I/O to decide happens before the slot
// is claimed, so nothing is left on disk to repair.
func TestPrRefCmd_CodexOnRemoteRef_RefusesBeforeReserving(t *testing.T) {
	ledger := newTmuxLedger("forgectl")
	cmd, out, client := remoteReviewCmdCapped(t, ledger, config.Config{Pr: config.PrConfig{MaxConcurrent: 4}})
	cmd.SetArgs([]string{"cameronsjo/forgectl#42", "--agent", "codex"})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("want a refusal for --agent codex on a remote ref, got nil")
	}
	if !strings.Contains(err.Error(), "codex") {
		t.Errorf("error = %q, want the Codex confinement refusal", err.Error())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing printed on refusal", out.String())
	}
	summaries, unreadable, listErr := client.List(context.Background())
	if listErr != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, listErr)
	}
	if len(summaries) != 0 {
		t.Errorf("summaries = %+v, want none — a pure policy refusal must reserve nothing", summaries)
	}
}

// TestPrRefCmd_PrepareFailureParksTheReservation is the leak the bulk path
// already avoided: a `gh` failure after the slot is claimed used to leave a
// `preparing` record holding that slot forever, so four transient failures
// would exhaust a default cap of four.
func TestPrRefCmd_PrepareFailureParksTheReservation(t *testing.T) {
	fakeClaudeBin(t)
	reviewTempRoot(t)
	ledger := newTmuxLedger("forgectl")
	ghCalls := 0
	fake := ledger.runnerWith(func(name string, args []string) (string, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "view" {
			ghCalls++
			if ghCalls == 1 {
				return "", errors.New("boom: gh could not reach the forge")
			}
			return `{"headRefName":"feature","headRefOid":"abc123",` +
				`"headRepositoryOwner":{"login":"cameronsjo"},"headRepository":{"name":"forgectl"}}`, nil
		}
		return "", nil
	})
	client := pr.New(fake,
		pr.WithSessionsDir(t.TempDir()),
		pr.WithFindingsDir(t.TempDir()),
		pr.WithTmuxSession(ledger.session),
		pr.WithDispatchWait(func(context.Context) error { return nil }),
	)
	cfg := config.Config{Pr: config.PrConfig{MaxConcurrent: 1}}
	newCmd := func() *cobra.Command {
		c := newPrCmdForClient(cfg, client, netpkg.New(fake), filepath.Join(t.TempDir(), "reviewed.json"), theme.Theme{})
		c.SetOut(new(bytes.Buffer))
		c.SetErr(new(bytes.Buffer))
		c.SilenceUsage = true
		return c
	}

	first := newCmd()
	first.SetArgs([]string{"cameronsjo/forgectl#42"})
	err := first.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("want the gh failure to propagate, got nil")
	}
	// The gh failure itself, not a bookkeeping error. gh's own text stays
	// out of it: that is host-chosen stderr (#658).
	if !strings.Contains(err.Error(), "gh pr view cameronsjo/forgectl#42: gh failed") || strings.Contains(err.Error(), "boom") {
		t.Errorf("error = %q, want the categorical gh failure, not a bookkeeping error", err.Error())
	}

	summaries, unreadable, listErr := client.List(context.Background())
	if listErr != nil || unreadable != 0 {
		t.Fatalf("List: %+v, %d, %v", summaries, unreadable, listErr)
	}
	if len(summaries) != 1 {
		t.Fatalf("summaries = %+v, want exactly one parked record", summaries)
	}
	if summaries[0].Phase() != pr.PhaseNeedsRepair {
		t.Fatalf("phase = %q, want %q — a failed reservation must be parked, not left preparing",
			summaries[0].Phase(), pr.PhaseNeedsRepair)
	}
	if reason := summaries[0].RepairReason(); !strings.Contains(reason, "gh pr view cameronsjo/forgectl#42: gh failed") || strings.Contains(reason, "boom") {
		t.Errorf("reason = %q, want it to carry why the prepare failed", summaries[0].RepairReason())
	}

	// The slot is free again...
	if _, live, free, ok := client.Admit(context.Background(), cfg.Pr.MaxConcurrent); !ok || free != 1 || live != 0 {
		t.Errorf("Admit = live %d, free %d, ok %v; want live 0, free 1 — a parked record holds no slot", live, free, ok)
	}
	// ...and the same ref is admitted on retry, now that gh answers.
	retry := newCmd()
	retry.SetArgs([]string{"cameronsjo/forgectl#42", "--no-verify"})
	if err := retry.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("retry of the same ref: unexpected error: %v", err)
	}
}
