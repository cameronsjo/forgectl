package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	branchpkg "github.com/cameronsjo/forgectl/internal/branch"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/theme"
)

func TestBranchReportJSON_GroupsAreArraysWithFields(t *testing.T) {
	r := branchpkg.Report{
		SafeToDelete: []branchpkg.Classification{{
			Info:   branchpkg.Info{Name: "feat/x", LocalExists: true, UpstreamGone: true},
			Reason: "PR #1 merged",
		}},
	}
	var buf bytes.Buffer
	if err := writeJSON(&buf, newBranchReportJSON(r)); err != nil {
		t.Fatal(err)
	}
	var got map[string][]map[string]any
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v\n%s", err, buf.String())
	}
	if string(raw["open_prs_unknown"]) != "false" {
		t.Errorf("open_prs_unknown = %s, want false", raw["open_prs_unknown"])
	}
	delete(raw, "open_prs_unknown")
	rest, _ := json.Marshal(raw)
	if err := json.Unmarshal(rest, &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, buf.String())
	}
	if got["blocked"] == nil || len(got["blocked"]) != 0 || got["needs_attention"] == nil {
		t.Errorf("empty groups must be [], got %s", buf.String())
	}
	row := got["safe_to_delete"][0]
	if row["name"] != "feat/x" || row["reason"] != "PR #1 merged" || row["local"] != true ||
		row["remote"] != false || row["upstream_gone"] != true {
		t.Errorf("row = %v", row)
	}
}

// TestBranchReportJSON_FlagsUnknownOpenPRs pins that --json carries the
// failed open-PR listing, so a script reading safe_to_delete can tell that no
// branch was checked against open PRs (#1690).
func TestBranchReportJSON_FlagsUnknownOpenPRs(t *testing.T) {
	r := branchpkg.Report{
		SafeToDelete:   []branchpkg.Classification{{Info: branchpkg.Info{Name: "feat/x", LocalExists: true}}},
		OpenPRsUnknown: true,
	}
	var buf bytes.Buffer
	if err := writeJSON(&buf, newBranchReportJSON(r)); err != nil {
		t.Fatal(err)
	}
	var got struct {
		OpenPRsUnknown *bool `json:"open_prs_unknown"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, buf.String())
	}
	if got.OpenPRsUnknown == nil || !*got.OpenPRsUnknown {
		t.Errorf("open_prs_unknown missing or false in %s", buf.String())
	}
}

func TestBranchCmd_JSONRefusedWithApplyBeforeAnyGit(t *testing.T) {
	runner := &exec.FakeRunner{}
	cmd := newBranchCmdForClient(branchpkg.New(runner), theme.Theme{})
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--json", "--apply"})
	err := cmd.ExecuteContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--apply") {
		t.Fatalf("error = %v, want a refusal naming --apply", err)
	}
	if runner.Last().Name != "" {
		t.Errorf("git ran despite the refusal: %#v", runner.Last())
	}
}
