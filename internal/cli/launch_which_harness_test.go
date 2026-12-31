package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

type whichPostureDoc struct {
	Harness        string  `json:"harness"`
	Model          string  `json:"model"`
	Effort         string  `json:"effort"`
	EffortSource   *string `json:"effort_source"`
	PermissionMode string  `json:"permission_mode"`
	AllowDanger    bool    `json:"allow_danger"`
}

func runWhichJSON(t *testing.T, h *harness, body string, args ...string) whichPostureDoc {
	t.Helper()
	if err := os.WriteFile(childConfigPath(h.base), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _ := h.run(t, append([]string{"which", "--json"}, args...)...)
	var doc whichPostureDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	return doc
}

// TestIntegration_LaunchWhich_HarnessKeepsProjectPosture: `launch which
// --harness` reports the posture that `launch --harness` starts, so a matched
// project block's own values beat the [launch.defaults.<harness>] block here too.
func TestIntegration_LaunchWhich_HarnessKeepsProjectPosture(t *testing.T) {
	h := newHarness(t)
	doc := runWhichJSON(t, h, fmt.Sprintf(`[launch.defaults.agy]
model = "block-model"
permission_mode = "bypassPermissions"
allow_danger = true

[[launch.project]]
match = %q
model = "sonnet"
permission_mode = "plan"
allow_danger = false
`, h.cwd), "--harness", "agy")
	if doc.Harness != "agy" || doc.Model != "block-model" {
		t.Errorf("harness %q, model %q; want agy with its block's model", doc.Harness, doc.Model)
	}
	if doc.PermissionMode != "plan" || doc.AllowDanger {
		t.Errorf("permission_mode %q, allow_danger %t; want the project's plan and false", doc.PermissionMode, doc.AllowDanger)
	}
}

// TestIntegration_LaunchWhich_EffortSource pins effort_source, which lets a
// consumer (dotfiles' settings overlays) tell an effort someone chose from the
// level forgectl derives for the model.
func TestIntegration_LaunchWhich_EffortSource(t *testing.T) {
	h := newHarness(t)
	project := fmt.Sprintf("[[launch.project]]\nmatch = %q\n", h.cwd)
	tests := []struct {
		name   string
		body   string
		args   []string
		effort string
		source string // "" = absent
	}{
		{"derived from the model", "[launch.defaults]\nmodel = \"opus\"\n", nil, "medium", "derived"},
		{"defaults", "[launch.defaults]\nmodel = \"opus\"\neffort = \"medium\"\n", nil, "medium", "configured"},
		{"per-harness block", "[launch.defaults.claude]\neffort = \"low\"\n", []string{"--harness", "claude"}, "low", "configured"},
		{"per-harness block sets only the model", "[launch.defaults.claude]\nmodel = \"sonnet\"\n", nil, "high", "derived"},
		{"project block", project + "effort = \"max\"\n", nil, "max", "configured"},
		{"project block sets only the model", project + "model = \"sonnet\"\n", nil, "high", "derived"},
		{"override to a block with an effort", "[launch.defaults.agy]\neffort = \"high\"\n", []string{"--harness", "agy"}, "high", "configured"},
		{"override drops the other harness's effort", "[launch.defaults]\nharness = \"agy\"\neffort = \"high\"\n", []string{"--harness", "claude"}, "medium", "derived"},
		{"no effort", "[launch.defaults]\nharness = \"agy\"\n", nil, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc := runWhichJSON(t, h, tc.body, tc.args...)
			got := ""
			if doc.EffortSource != nil {
				got = *doc.EffortSource
			}
			if doc.Effort != tc.effort || got != tc.source || (doc.EffortSource != nil) != (tc.source != "") {
				t.Errorf("effort %q, effort_source %q; want %q, %q", doc.Effort, got, tc.effort, tc.source)
			}
		})
	}
}
