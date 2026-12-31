package launch

import (
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestResolve_PerHarnessDefaults covers the [launch.defaults.<harness>] layer:
// it overrides the top-level scalars for the harness that launches, loses to a
// project block, and is a no-op for a harness with no block.
func TestResolve_PerHarnessDefaults(t *testing.T) {
	cwd := "/home/u/work"

	t.Run("overrides top-level scalars for the default harness", func(t *testing.T) {
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness:        "claude",
			Model:          "opus",
			PermissionMode: "plan",
			Claude: &config.LaunchHarnessDefaults{
				Model:          "sonnet",
				PermissionMode: "acceptEdits",
				Effort:         "high",
			},
		}}
		got := resolveAt(lc, cwd)
		if got.Model != "sonnet" {
			t.Errorf("Model = %q, want sonnet (per-harness wins over top-level opus)", got.Model)
		}
		if got.PermissionMode != "acceptEdits" {
			t.Errorf("PermissionMode = %q, want acceptEdits", got.PermissionMode)
		}
		if got.Effort != "high" {
			t.Errorf("Effort = %q, want high", got.Effort)
		}
	})

	t.Run("agy and claude carry independent defaults", func(t *testing.T) {
		// Default harness is claude; an agy block holds agy's own posture.
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness: "claude",
			Model:   "opus",
			Claude:  &config.LaunchHarnessDefaults{Effort: "medium"},
			Agy:     &config.LaunchHarnessDefaults{Model: "Gemini Carbon (High)", Effort: "high", PermissionMode: "acceptEdits"},
		}}
		// claude launch
		if got := resolveAt(lc, cwd); got.Model != "opus" || got.Effort != "medium" {
			t.Errorf("claude: Model=%q Effort=%q, want opus/medium", got.Model, got.Effort)
		}
		// agy launch via a project block that only switches the harness
		lc.Projects = []config.LaunchProject{{Match: cwd, Harness: "agy"}}
		got := resolveAt(lc, cwd)
		if got.Harness != "agy" {
			t.Fatalf("Harness = %q, want agy", got.Harness)
		}
		if got.Model != "Gemini Carbon (High)" {
			t.Errorf("agy Model = %q, want the agy default (no claude opus leak)", got.Model)
		}
		if got.Effort != "high" {
			t.Errorf("agy Effort = %q, want high", got.Effort)
		}
		if got.PermissionMode != "acceptEdits" {
			t.Errorf("agy PermissionMode = %q, want acceptEdits", got.PermissionMode)
		}
	})

	t.Run("project block beats the per-harness default", func(t *testing.T) {
		lc := config.LaunchConfig{
			Defaults: config.LaunchDefaults{
				Harness: "claude",
				Claude:  &config.LaunchHarnessDefaults{Model: "sonnet", PermissionMode: "acceptEdits"},
			},
			Projects: []config.LaunchProject{{Match: cwd, Model: "opus"}},
		}
		got := resolveAt(lc, cwd)
		if got.Model != "opus" {
			t.Errorf("Model = %q, want opus (project block wins over per-harness)", got.Model)
		}
		if got.PermissionMode != "acceptEdits" {
			t.Errorf("PermissionMode = %q, want acceptEdits (per-harness still applies)", got.PermissionMode)
		}
	})

	t.Run("--harness override honors the per-harness block", func(t *testing.T) {
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness: "claude",
			Model:   "opus",
			Agy:     &config.LaunchHarnessDefaults{Model: "Gemini Carbon (High)", Effort: "high", PermissionMode: "acceptEdits"},
		}}
		base := resolveAt(lc, cwd)
		got, err := applyHarnessOverride(base, lc, nil, "agy")
		if err != nil {
			t.Fatalf("applyHarnessOverride: %v", err)
		}
		if got.Harness != "agy" || got.Model != "Gemini Carbon (High)" || got.Effort != "high" || got.PermissionMode != "acceptEdits" {
			t.Errorf("override agy = {%q %q %q %q}, want agy/Gemini Carbon (High)/high/acceptEdits",
				got.Harness, got.Model, got.Effort, got.PermissionMode)
		}
	})

	t.Run("no block for a harness is a no-op", func(t *testing.T) {
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{
			Harness: "claude",
			Model:   "opus",
			Agy:     &config.LaunchHarnessDefaults{Model: "should-not-apply"},
		}}
		if got := resolveAt(lc, cwd); got.Model != "opus" {
			t.Errorf("Model = %q, want opus (agy block must not touch a claude launch)", got.Model)
		}
	})
}
