package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// execTopLevelEnv execs `forgectl <args…>`, not `forgectl launch <args…>`,
// with extraEnv appended.
func (h *harness) execTopLevelEnv(t *testing.T, extraEnv []string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(t.Context(), h.bin, args...) //nolint:gosec // G204: the test-built binary
	cmd.Dir = h.cwd
	cmd.Env = append(append([]string{}, h.env...), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// configLaunchResolved is the part of `config --json` that says what launch
// runs with.
type configLaunchResolved struct {
	LaunchResolved struct {
		Model      string `json:"model"`
		Projects   int    `json:"projects"`
		ConfigPath string `json:"config_path"`
		ConfigNote string `json:"config_note"`
	} `json:"launch_resolved"`
}

// TestIntegration_Config_ShowsTheLegacyLaunchProfile pins forgectl#1702: with
// no [launch] section and an unmigrated claunch.conf, launch runs with the
// legacy profile, so `forgectl config` must show that profile and its file,
// and must not migrate anything to do so.
func TestIntegration_Config_ShowsTheLegacyLaunchProfile(t *testing.T) {
	for name, env := range map[string][]string{
		"migration skipped": {"FORGECTL_SKIP_LEGACY_MIGRATE=1"},
		"not yet migrated":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			h := newLegacyHarness(t)
			legacy := legacyConfigPath(h.base)
			body := "[defaults]\nmodel = \"sonnet\"\n\n[[project]]\nmatch = \"/x\"\nmodel = \"opus\"\n"
			if err := os.WriteFile(legacy, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(childConfigPath(h.base)) //nolint:gosec // G304: the harness's own fixture
			if err != nil {
				t.Fatal(err)
			}

			stdout, stderr, err := h.execTopLevelEnv(t, env, "config", "--json")
			if err != nil {
				t.Fatalf("config --json: %v\n%s", err, stderr)
			}
			var got configLaunchResolved
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("decode: %v\n%s", err, stdout)
			}
			lr := got.LaunchResolved
			if lr.Model != "sonnet" || lr.Projects != 1 || lr.ConfigPath != legacy || lr.ConfigNote != "legacy" {
				t.Errorf("launch_resolved = %+v, want the legacy profile (sonnet, 1 project) from %s", lr, legacy)
			}
			if text, _, err := h.execTopLevelEnv(t, env, "config"); err != nil || !strings.Contains(text, legacy) {
				t.Errorf("the text output does not name %s (%v):\n%s", legacy, err, text)
			}

			after, err := os.ReadFile(childConfigPath(h.base)) //nolint:gosec // G304: as above
			if err != nil || string(after) != string(before) {
				t.Errorf("config rewrote config.toml (%v):\n%s", err, after)
			}
			if _, err := os.Stat(legacy); err != nil {
				t.Errorf("config retired claunch.conf: %v", err)
			}
		})
	}
}

// TestIntegration_Config_EmptyLaunchTableShadowsLegacy: an empty [launch]
// table is still the authoritative section when migration is switched off, for
// config as for launch.
func TestIntegration_Config_EmptyLaunchTableShadowsLegacy(t *testing.T) {
	h := newLegacyHarness(t)
	if err := os.WriteFile(childConfigPath(h.base), []byte("[launch]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := h.execTopLevelEnv(t, []string{"FORGECTL_SKIP_LEGACY_MIGRATE=1"}, "config", "--json")
	if err != nil {
		t.Fatalf("config --json: %v\n%s", err, stderr)
	}
	var got configLaunchResolved
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	if lr := got.LaunchResolved; lr.Model != "opus" || lr.ConfigNote != "" || lr.ConfigPath != childConfigPath(h.base) {
		t.Errorf("launch_resolved = %+v, want config.toml's built-in defaults", lr)
	}
}

// TestConfig_UnparseableFileDoesNotClaimTheLegacyProfile: when config.toml
// does not parse, whether it has a [launch] section is unknown and launch
// refuses to run, so the legacy profile must not be presented as in effect.
func TestConfig_UnparseableFileDoesNotClaimTheLegacyProfile(t *testing.T) {
	view := effectiveLaunchView(nil, config.Config{}, config.Report{Path: "/x/config.toml", Found: true, DecodeErr: errors.New("bad")})
	if view.ConfigPath != "/x/config.toml" || view.ConfigNote == "legacy" || view.ConfigNote == "" {
		t.Errorf("source = %q %q, want config.toml with a note that it did not parse", view.ConfigPath, view.ConfigNote)
	}
}

// TestIntegration_Config_ShowsAPendingLegacyMerge: without the skip variable a
// launch first merges claunch.conf into [launch] and runs with the result, so
// config must agree with the `launch which` that follows it.
func TestIntegration_Config_ShowsAPendingLegacyMerge(t *testing.T) {
	for name, section := range map[string]string{
		"partial section": "[launch.defaults]\nmodel = \"opus\"\n",
		"empty section":   "[launch]\n",
	} {
		t.Run(name, func(t *testing.T) {
			h := newLegacyHarness(t)
			cfgPath, legacy := childConfigPath(h.base), legacyConfigPath(h.base)
			if err := os.WriteFile(cfgPath, []byte(section), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte("[defaults]\nmodel = \"sonnet\"\npermission_mode = \"acceptEdits\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			type posture struct {
				Model          string `json:"model"`
				PermissionMode string `json:"permission_mode"`
				ConfigNote     string `json:"config_note"`
			}
			var got struct {
				LaunchResolved posture `json:"launch_resolved"`
			}
			stdout, stderr, err := h.execTopLevelEnv(t, nil, "config", "--json")
			if err != nil {
				t.Fatalf("config --json: %v\n%s", err, stderr)
			}
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatal(err)
			}
			if after, err := os.ReadFile(cfgPath); err != nil || string(after) != section { //nolint:gosec // G304: the harness's own fixture
				t.Fatalf("config changed config.toml: %q, %v", after, err)
			}
			if got.LaunchResolved.ConfigNote != launchNoteMergePending {
				t.Errorf("config_note = %q, want the pending merge", got.LaunchResolved.ConfigNote)
			}

			var which posture
			stdout, _ = h.run(t, "which", "--json")
			if err := json.Unmarshal([]byte(stdout), &which); err != nil {
				t.Fatal(err)
			}
			if got.LaunchResolved.Model != which.Model || got.LaunchResolved.PermissionMode != which.PermissionMode || which.PermissionMode != "acceptEdits" {
				t.Errorf("config shows %+v, launch which shows %+v", got.LaunchResolved, which)
			}
		})
	}
}

// TestIntegration_Config_RefusedMergeShowsTheUnmergedProfile: the migration
// refuses a config.toml that fails its check, even in a section launch does not
// use, and launch then runs unmerged. config must not claim a pending merge.
func TestIntegration_Config_RefusedMergeShowsTheUnmergedProfile(t *testing.T) {
	const launchSection = "[launch.defaults]\nmodel = \"opus\"\n"
	for name, invalid := range map[string]string{
		"unknown resume key": "\n[resume]\nno_such_key = true\n",
		"bad theme":          "\n[theme]\npreset = \"neon\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			h := newLegacyHarness(t)
			cfgPath := childConfigPath(h.base)
			if err := os.WriteFile(cfgPath, []byte(launchSection+invalid), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := config.ValidatePath(cfgPath); err == nil {
				t.Fatal("precondition: the config must fail the migration's check")
			}
			if err := os.WriteFile(legacyConfigPath(h.base), []byte("[defaults]\npermission_mode = \"acceptEdits\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			type posture struct {
				Model          string `json:"model"`
				PermissionMode string `json:"permission_mode"`
				ConfigNote     string `json:"config_note"`
			}
			var got struct {
				LaunchResolved posture `json:"launch_resolved"`
			}
			stdout, stderr, err := h.execTopLevelEnv(t, nil, "config", "--json")
			if err != nil {
				t.Fatalf("config --json: %v\n%s", err, stderr)
			}
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatal(err)
			}
			var which posture
			stdout, _ = h.run(t, "which", "--json")
			if err := json.Unmarshal([]byte(stdout), &which); err != nil {
				t.Fatal(err)
			}
			if which.PermissionMode == "acceptEdits" {
				t.Fatalf("precondition: launch must run unmerged, got %+v", which)
			}
			if got.LaunchResolved != which {
				t.Errorf("config shows %+v, launch which shows %+v", got.LaunchResolved, which)
			}
		})
	}
}
