package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// unmigratableSiblingHarness builds a claunch directory holding a config.toml
// and no claunch.conf — the shape forgectl#417 reports. forgectl migrates the
// historical claunch.conf format only, so this file is neither a migration
// source nor absent, and reporting it as absent sends the operator looking for
// a file that is right there.
func unmigratableSiblingHarness(t *testing.T) *harness {
	t.Helper()
	h := newLegacyHarnessWithBody(t, "")
	legacyPath := legacyConfigPath(h.base)
	if err := os.Remove(legacyPath); err != nil {
		t.Fatalf("remove claunch.conf: %v", err)
	}
	sibling := filepath.Join(filepath.Dir(legacyPath), "config.toml")
	if err := os.WriteFile(sibling, []byte("[defaults]\nmodel = \"opus\"\n"), 0o600); err != nil {
		t.Fatalf("write sibling config.toml: %v", err)
	}
	return h
}

func TestIntegration_LaunchMigrate_NamesAnUnmigratableSibling(t *testing.T) {
	h := unmigratableSiblingHarness(t)

	stdout, stderr, err := h.exec("migrate")
	if err == nil {
		t.Fatal("`launch migrate` succeeded with no claunch.conf present, want a non-zero exit")
	}
	sibling := filepath.Join(filepath.Dir(legacyConfigPath(h.base)), "config.toml")
	// The full path is asserted on stdout, where the styled error renderer
	// cannot title-case it into something uncopyable (#418 review).
	if !strings.Contains(stdout, sibling) {
		t.Errorf("stdout = %q, want it to name the full path %q", stdout, sibling)
	}
	if !strings.Contains(stdout, "cannot migrate it") {
		t.Errorf("stdout = %q, want it to say forgectl cannot migrate the file", stdout)
	}
	// The absent-file wording must be gone from the message itself, not merely
	// reshaped by the renderer — asserting the lowercase form alone passed
	// against a message that literally opened with it (#418 review).
	both := strings.ToLower(stdout + stderr)
	if strings.Contains(both, "no legacy claunch.conf found") {
		t.Errorf("output = %q, a present-but-unmigratable file must not be reported as absent", both)
	}
	// Probed, never read: the file stays exactly as written.
	got, err := os.ReadFile(sibling) //nolint:gosec // a path this test just constructed under t.TempDir
	if err != nil || !strings.Contains(string(got), "opus") {
		t.Fatalf("sibling config.toml = %q, error %v; want it untouched", got, err)
	}
}

func TestIntegration_LaunchDoctor_NamesAnUnmigratableSibling(t *testing.T) {
	h := unmigratableSiblingHarness(t)

	stdout, _ := h.run(t, "doctor")

	sibling := filepath.Join(filepath.Dir(legacyConfigPath(h.base)), "config.toml")
	if !strings.Contains(stdout, sibling) {
		t.Errorf("doctor stdout = %q, want it to name the full path %q", stdout, sibling)
	}
	if !strings.Contains(stdout, "cannot migrate it") {
		t.Errorf("doctor stdout = %q, want it to say forgectl cannot migrate the file", stdout)
	}
}

// TestIntegration_LaunchDoctor_SilentWithoutASibling is the control: without
// it the assertions above could pass against an implementation that prints the
// line unconditionally.
func TestIntegration_LaunchDoctor_SilentWithoutASibling(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "")
	if err := os.Remove(legacyConfigPath(h.base)); err != nil {
		t.Fatalf("remove claunch.conf: %v", err)
	}

	stdout, _ := h.run(t, "doctor")

	if strings.Contains(stdout, "cannot migrate") {
		t.Errorf("doctor stdout = %q, want no unmigratable-sibling line when there is no sibling", stdout)
	}
}

// TestIntegration_LaunchDoctor_UnrepresentableLegacy_Warns closes the one
// surface the #417 refusal was otherwise unpinned on. `which` and `migrate`
// both have their own tests; doctor reaches the same refusal through a
// different print path (its `notice` line), so a change that dropped the
// notice there would go unnoticed everywhere else.
func TestIntegration_LaunchDoctor_UnrepresentableLegacy_Warns(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "[defaults]\nmodel = \"opus\"\nunknown_field = \"x\"\n")

	stdout, _ := h.run(t, "doctor")

	if !strings.Contains(stdout, "unknown_field") {
		t.Errorf("doctor stdout = %q, want it to name the field forgectl cannot represent", stdout)
	}
	if _, err := os.Stat(legacyConfigPath(h.base)); err != nil {
		t.Fatalf("legacy claunch.conf was retired by `doctor` despite the refusal: %v", err)
	}
}

// TestIntegration_Launch_HostileUndecodedKeyIsNeutralized closes the #417
// refusal's render loop end to end: an undecoded key name is attacker-
// influenceable content read out of a config file, and it now reaches the
// terminal on three surfaces. A bidi override decodes cleanly through TOML (it
// is not a TOML control character), so termsafe is the only thing standing
// between the file and the operator's terminal.
func TestIntegration_Launch_HostileUndecodedKeyIsNeutralized(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "[defaults]\nmodel = \"opus\"\n\"own\u202eresrever\" = 1\n")

	stdout, stderr := h.run(t, "which")
	both := stdout + stderr

	if strings.ContainsRune(both, '\u202e') {
		t.Errorf("a raw bidi override reached the terminal unescaped; output = %q", both)
	}
	// Neutralized, not dropped — the operator still has to be able to find the
	// key in their file.
	if !strings.Contains(both, "resrever") {
		t.Errorf("output = %q, want the key still identifiable after escaping", both)
	}
	if _, err := os.Stat(legacyConfigPath(h.base)); err != nil {
		t.Fatalf("legacy claunch.conf was retired despite the refusal: %v", err)
	}
}

// TestIntegration_LaunchDoctor_WhollyUnrepresentableLegacy_Warns covers the
// input class the first doctor test missed. That fixture carried a modelled
// `model` key, so `lc` was non-zero and doctor took its `default` arm — the
// one arm that prints the notice. A legacy file forgectl models *nothing* of
// leaves `lc` zero, takes the "no launch profiles configured" arm, and
// reported exactly that while a refused claunch.conf sat right there: the same
// defect the sibling probe exists to fix, one filename over.
func TestIntegration_LaunchDoctor_WhollyUnrepresentableLegacy_Warns(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "[gateway]\ntoken = \"y\"\n")

	stdout, _ := h.run(t, "doctor")

	if !strings.Contains(stdout, "gateway") {
		t.Errorf("doctor stdout = %q, want it to name the fields forgectl cannot represent", stdout)
	}
	if _, err := os.Stat(legacyConfigPath(h.base)); err != nil {
		t.Fatalf("legacy claunch.conf was retired despite the refusal: %v", err)
	}
}

// TestIntegration_LaunchDoctor_LabelsTheLegacySourceOnRefusal covers a label
// that named the wrong file. autoMigrateOrWarnLegacyLaunch returns the legacy
// profile when migration is declined, the caller assigns it into cfg.Launch,
// and resolveLaunchConfig then could not tell it from a real [launch] section
// — so doctor credited config.toml for a profile that came from claunch.conf,
// naming a path that may not even exist (#418 review).
func TestIntegration_LaunchDoctor_LabelsTheLegacySourceOnRefusal(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "[defaults]\nmodel = \"opus\"\nunknown_field = \"x\"\n")

	stdout, _ := h.run(t, "doctor")

	// The refusal notice on the line above already carries the legacy path, so
	// a bare Contains for it passes with or without the label fix. Assert the
	// launch-config line itself (#418 review).
	wantLabel := "launch config: \"" + legacyConfigPath(h.base) + " (legacy)\""
	if !strings.Contains(stdout, wantLabel) {
		t.Errorf("doctor stdout = %q, want the launch config line to read %q", stdout, wantLabel)
	}
	if strings.Contains(stdout, "launch config: \""+childConfigPath(h.base)+"\"") {
		t.Errorf("doctor stdout = %q, credits config.toml for a profile that came from the legacy file", stdout)
	}
}

// TestIntegration_LaunchDoctor_LabelsTheLegacySourceWhenMigrationIsSkipped is
// the same defect on the documented opt-out. FORGECTL_SKIP_LEGACY_MIGRATE=1 is
// the supported way to keep a legacy file, so it is the path most likely to be
// read — and it credited config.toml too.
func TestIntegration_LaunchDoctor_LabelsTheLegacySourceWhenMigrationIsSkipped(t *testing.T) {
	h := newLegacyHarnessWithBody(t, "[defaults]\nmodel = \"opus\"\n")

	stdout, _ := h.runWithEnv(t, []string{"FORGECTL_SKIP_LEGACY_MIGRATE=1"}, "doctor")

	wantLabel := "launch config: \"" + legacyConfigPath(h.base) + " (legacy)\""
	if !strings.Contains(stdout, wantLabel) {
		t.Errorf("doctor stdout = %q, want the launch config line to read %q", stdout, wantLabel)
	}
	if strings.Contains(stdout, "launch config: \""+childConfigPath(h.base)+"\"") {
		t.Errorf("doctor stdout = %q, credits config.toml for a profile that came from the legacy file", stdout)
	}
}

// TestIntegration_LaunchDoctor_JSON pins `launch doctor --json` (#482):
// stdout is exactly one JSON document with the checks/healthy field set, each
// check carries name/state/detail, the OTLP endpoint gets the same redaction
// the human line applies (query and userinfo hidden), and the exit code
// matches the human path's — this config is one `pr` refuses, so both exit
// non-zero.
func TestIntegration_LaunchDoctor_JSON(t *testing.T) {
	h := newHarness(t)
	const secret = "s3cr3t-482"
	body := "[bench]\ntelemetry = true\notlp_endpoint = \"http://user:" + secret + "@collector:4318/v1?api_key=" + secret + "\"\n" //nolint:gosec // G101: a fake credential the output must hide
	f, err := os.OpenFile(childConfigPath(h.base), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open config: %v", err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatalf("append config: %v", err)
	}
	_ = f.Close()

	stdout, stderr, jsonErr := h.exec("doctor", "--json")
	_, _, humanErr := h.exec("doctor")
	if (jsonErr == nil) != (humanErr == nil) {
		t.Fatalf("exit differs: --json err=%v, human err=%v", jsonErr, humanErr)
	}
	if jsonErr == nil {
		t.Fatalf("doctor --json exited 0 for a config pr refuses; stdout=%s", stdout)
	}
	if strings.Contains(stdout+stderr, secret) {
		t.Fatalf("output leaked the endpoint secret:\nstdout=%s\nstderr=%s", stdout, stderr)
	}
	// The checks on stdout are the verdict: no error frame on top of them
	// (forgectl#862).
	if strings.Contains(stderr, "doctor found problems") {
		t.Errorf("stderr = %q, want no error frame under --json", stderr)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &fields); err != nil {
		t.Fatalf("stdout is not a single JSON document: %v\n%s", err, stdout)
	}
	if len(fields) != 2 || fields["checks"] == nil || fields["healthy"] == nil {
		t.Errorf("field set = %v, want exactly checks and healthy", fields)
	}
	var got launchDoctorJSON
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Healthy {
		t.Error("healthy = true, want false for a non-zero exit")
	}
	var telemetry, reviewEnv bool
	for _, c := range got.Checks {
		if c.Name == "" || c.Detail == "" {
			t.Errorf("check has an empty name or detail: %+v", c)
		}
		switch c.State {
		case "ok", "warn", "fail":
		default:
			t.Errorf("check %q has state %q, want ok|warn|fail", c.Name, c.State)
		}
		if c.Name == "telemetry" {
			telemetry = true
			if !strings.Contains(c.Detail, "[userinfo hidden]") || !strings.Contains(c.Detail, "[query hidden]") {
				t.Errorf("telemetry detail = %q, want userinfo and query hidden", c.Detail)
			}
		}
		if c.Name == "review_window_env" && c.State == "fail" {
			reviewEnv = true
		}
	}
	if !telemetry || !reviewEnv {
		t.Errorf("checks = %+v, want a telemetry check and a failing review_window_env check", got.Checks)
	}
}

// TestWriteLaunchDoctorJSON_EmptyChecksIsArray pins the [] rule for the
// wire shape: no checks encodes "checks": [], never null.
func TestWriteLaunchDoctorJSON_EmptyChecksIsArray(t *testing.T) {
	var out bytes.Buffer
	if err := writeLaunchDoctorJSON(&out, nil, true); err != nil {
		t.Fatalf("write: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out.String())
	}
	if string(got["checks"]) != "[]" {
		t.Errorf("checks = %s, want []", got["checks"])
	}
}

// An unresolvable home fails the profile check once, with the cause. It must
// not also report the harness as unsupported: the defaults still resolve, and a
// zero Profile would add a second, misleading failure.
func TestLaunchDoctor_UnresolvedHomeReportsOnlyTheCause(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if _, err := os.UserHomeDir(); err == nil {
		t.Skip("this platform resolves a home without HOME")
	}
	cfg := config.Config{Launch: config.LaunchConfig{
		Projects: []config.LaunchProject{{Match: "~/work"}},
	}}
	var out bytes.Buffer
	cmd := newLaunchDoctorCmd(nil, cfg, theme.Theme{})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	_ = cmd.Execute()
	got := out.String()
	if !strings.Contains(got, "launch profile cannot be resolved") {
		t.Errorf("doctor output missing the home failure:\n%s", got)
	}
	if strings.Contains(got, "unsupported launch harness") {
		t.Errorf("doctor added a misleading harness failure:\n%s", got)
	}
}

// TestLaunchDoctor_FailsOnARelativeMatch pins forgectl#1700: a relative
// [[launch.project]] match never matches the absolute cwd, so the block it
// guards never applies. Doctor fails and names the match.
func TestLaunchDoctor_FailsOnARelativeMatch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := config.Config{Launch: config.LaunchConfig{
		Projects: []config.LaunchProject{{Match: "Projects/foo"}},
	}}
	var out bytes.Buffer
	cmd := newLaunchDoctorCmd(nil, cfg, theme.Theme{})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	got := out.String()
	if err == nil {
		t.Errorf("doctor exited 0 with a relative match:\n%s", got)
	}
	if !strings.Contains(got, "Projects/foo") || !strings.Contains(got, "~/") {
		t.Errorf("doctor output does not name the relative match and the fix:\n%s", got)
	}
}
