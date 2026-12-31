package launch

import (
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestBuildInvocation_HarnessOverrideKeepsProjectPosture pins the precedence of
// a `--harness` switch: [launch.defaults.<harness>] of the new harness wins over
// the top-level scalars and loses to what the matched project block sets itself.
// Overlaying the block over the finished profile turned a project's `plan` with
// allow_danger = false into bypassPermissions with allow_danger = true (#1841).
func TestBuildInvocation_HarnessOverrideKeepsProjectPosture(t *testing.T) {
	target := projectDir(t)
	loose := &config.LaunchHarnessDefaults{
		Model:          "block-model",
		Provider:       "block-provider",
		Effort:         "high",
		PermissionMode: "bypassPermissions",
		AllowDanger:    new(true),
		ApprovalPolicy: "never",
		Sandbox:        "danger-full-access",
	}
	strict := config.LaunchProject{
		Match:          target,
		Model:          "sonnet",
		Provider:       "project-provider",
		PermissionMode: "plan",
		AllowDanger:    new(false),
		ApprovalPolicy: "on-request",
		Sandbox:        "read-only",
	}
	type posture struct {
		Model, Provider, Mode string
		Danger                bool
		Approval, Sandbox     string
	}
	build := func(t *testing.T, lc config.LaunchConfig, harness string) posture {
		t.Helper()
		built, err := BuildInvocation(InvocationRequest{
			Config: lc, CWD: target, Harness: harness, StdoutTerminal: true,
			Resolve: fixedResolver(ResolvedBinary{Path: "/stub/" + harness}),
		})
		if err != nil {
			t.Fatalf("BuildInvocation: %v", err)
		}
		p := built.Profile
		if p.Harness != harness {
			t.Fatalf("Harness = %q, want %q", p.Harness, harness)
		}
		return posture{p.Model, p.Provider, p.PermissionMode, p.AllowDanger, p.ApprovalPolicy, p.Sandbox}
	}

	for _, harness := range []string{"agy", "codex", "pi"} {
		t.Run("project values win on "+harness, func(t *testing.T) {
			lc := config.LaunchConfig{
				Defaults: config.LaunchDefaults{Agy: loose, Codex: loose, Pi: loose},
				Projects: []config.LaunchProject{strict},
			}
			// The model is the exception: sonnet was picked for claude.
			want := posture{"block-model", "project-provider", "plan", false, "on-request", "read-only"}
			if got := build(t, lc, harness); got != want {
				t.Errorf("posture = %+v, want %+v", got, want)
			}
		})
	}

	t.Run("a field the project leaves unset takes the block's", func(t *testing.T) {
		lc := config.LaunchConfig{
			Defaults: config.LaunchDefaults{PermissionMode: "plan", Agy: loose},
			Projects: []config.LaunchProject{{Match: target, AllowDanger: new(false)}},
		}
		want := posture{"block-model", "block-provider", "bypassPermissions", false, "never", "danger-full-access"}
		if got := build(t, lc, "agy"); got != want {
			t.Errorf("posture = %+v, want %+v", got, want)
		}
	})

	t.Run("the block of the harness switched away from does not carry over", func(t *testing.T) {
		lc := config.LaunchConfig{
			Defaults: config.LaunchDefaults{PermissionMode: "plan", AllowDanger: new(false), Claude: loose},
			Projects: []config.LaunchProject{{Match: target, Sandbox: "workspace-write"}},
		}
		want := posture{"", "", "plan", false, "on-request", "workspace-write"}
		if got := build(t, lc, "agy"); got != want {
			t.Errorf("posture = %+v, want %+v", got, want)
		}
	})
}
