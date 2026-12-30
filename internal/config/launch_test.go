package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoad_LaunchSection(t *testing.T) {
	dir := redirectConfigDir(t)
	cfgDir := filepath.Join(dir, "forgectl")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	body := `[launch.defaults]
harness = "codex"
model = "opus"
permission_mode = "plan"
allow_danger = true
approval_policy = "never"
sandbox = "read-only"
effort = "low"
codex_binary_path = "/opt/codex"
provider = "lm-studio"
pi_binary_path = "/opt/pi"

[[launch.project]]
match = "~/Projects/minute"
model = "sonnet"
provider = "ollama"
effort = "xhigh"
env = { OTEL_EXPORTER = "otlp" }
add_dir = ["~/Projects/minute/shared"]

[[launch.project]]
match = "~/Projects/infrastructure"
add_dir = ["~/Projects/infrastructure/homelab"]
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	got := load(t)

	if got.Launch.Defaults.Model != "opus" {
		t.Errorf("Defaults.Model = %q, want %q", got.Launch.Defaults.Model, "opus")
	}
	if got.Launch.Defaults.AllowDanger == nil || *got.Launch.Defaults.AllowDanger != true {
		t.Errorf("Defaults.AllowDanger = %v, want pointer to true", got.Launch.Defaults.AllowDanger)
	}
	if got.Launch.Defaults.Harness != "codex" ||
		got.Launch.Defaults.ApprovalPolicy != "never" ||
		got.Launch.Defaults.Sandbox != "read-only" ||
		got.Launch.Defaults.CodexBinaryPath != "/opt/codex" ||
		got.Launch.Defaults.Provider != "lm-studio" ||
		got.Launch.Defaults.PiBinaryPath != "/opt/pi" {
		t.Errorf("harness launch defaults did not round-trip: %+v", got.Launch.Defaults)
	}
	if len(got.Launch.Projects) != 2 {
		t.Fatalf("len(Projects) = %d, want 2", len(got.Launch.Projects))
	}
	if got.Launch.Defaults.Effort != "low" {
		t.Errorf("Defaults.Effort = %q, want %q", got.Launch.Defaults.Effort, "low")
	}
	if got.Launch.Projects[0].Effort != "xhigh" {
		t.Errorf("Projects[0].Effort = %q, want %q", got.Launch.Projects[0].Effort, "xhigh")
	}
	if got.Launch.Projects[0].Model != "sonnet" {
		t.Errorf("Projects[0].Model = %q, want %q", got.Launch.Projects[0].Model, "sonnet")
	}
	if got.Launch.Projects[0].Provider != "ollama" {
		t.Errorf("Projects[0].Provider = %q, want %q", got.Launch.Projects[0].Provider, "ollama")
	}
	if got.Launch.Projects[0].Env["OTEL_EXPORTER"] != "otlp" {
		t.Errorf("Projects[0].Env[OTEL_EXPORTER] = %q, want %q", got.Launch.Projects[0].Env["OTEL_EXPORTER"], "otlp")
	}
	wantAddDir := []string{"~/Projects/infrastructure/homelab"}
	if len(got.Launch.Projects[1].AddDir) != 1 || got.Launch.Projects[1].AddDir[0] != wantAddDir[0] {
		t.Errorf("Projects[1].AddDir = %v, want %v", got.Launch.Projects[1].AddDir, wantAddDir)
	}
}

// TestLaunchConfig_EffortOnlyDefaultsIsNotZero guards a trap that is silent at
// three live call sites. LaunchConfig.IsZero drives whether config.toml's
// [launch] section is honored at all: report a populated section as zero and
// `forgectl launch` falls through to the legacy claunch.conf, the shadow
// warning never fires, and `launch doctor` reports "no launch profiles
// configured" — none of which surface as an error. A config setting ONLY
// `effort` is a legitimate section, so isZero has to know about the field.
func TestLaunchConfig_EffortOnlyDefaultsIsNotZero(t *testing.T) {
	lc := LaunchConfig{Defaults: LaunchDefaults{Effort: "high"}}
	if lc.IsZero() {
		t.Error("a [launch.defaults] setting only `effort` must not report as an absent section")
	}
	if !(LaunchConfig{}).IsZero() {
		t.Error("a genuinely empty LaunchConfig must still report as zero")
	}
}

// TestLaunchWorkerToolsDecode: tools decodes from TOML; an empty list stays
// set (non-nil) so the launch can refuse it, and either form makes [launch]
// non-empty.
func TestLaunchWorkerToolsDecode(t *testing.T) {
	cfg, err := DecodeStrict([]byte("[launch.worker]\ntools = [\"Bash\", \"Read\"]\n"))
	if err != nil {
		t.Fatalf("DecodeStrict: %v", err)
	}
	if !slices.Equal(cfg.Launch.Worker.Tools, []string{"Bash", "Read"}) || cfg.Launch.IsZero() {
		t.Errorf("tools = %q, IsZero %v", cfg.Launch.Worker.Tools, cfg.Launch.IsZero())
	}
	cfg, err = DecodeStrict([]byte("[launch.worker]\ntools = []\n"))
	if err != nil {
		t.Fatalf("DecodeStrict: %v", err)
	}
	if cfg.Launch.Worker.Tools == nil || cfg.Launch.IsZero() {
		t.Errorf("tools = [] decoded as unset: %#v, IsZero %v", cfg.Launch.Worker.Tools, cfg.Launch.IsZero())
	}
}

// TestLaunchConfig_InheritOnlyWorkerIsNotZero: a [launch.worker] that sets
// only inherit_launcher_mode is a real section, or a config.toml holding just
// that line would be read as no [launch] at all and take the legacy route.
func TestLaunchConfig_InheritOnlyWorkerIsNotZero(t *testing.T) {
	lc := LaunchConfig{Worker: LaunchWorker{InheritLauncherMode: true}}
	if lc.IsZero() {
		t.Error("a [launch.worker] setting only inherit_launcher_mode must not report as an absent section")
	}
}

func TestLaunchConfig_AgySkipPermissionsIsZero(t *testing.T) {
	lc := LaunchConfig{Defaults: LaunchDefaults{AgySkipPermissions: new(false)}}
	if lc.IsZero() {
		t.Error("a [launch.defaults] setting only agy_skip_permissions must not report as an absent section")
	}
}
