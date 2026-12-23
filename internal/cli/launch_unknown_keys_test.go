package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestIntegration_LaunchUnknownKeys_WarnAndFailDoctor pins forgectl#1699. A
// misspelled key under [launch] is ignored, so the built-in value applies in
// its place (allow_danger defaults to true) and a misspelled match skips its
// project block. `launch which` must name the keys on stderr, and `launch
// doctor` must fail on them instead of reporting the config healthy.
func TestIntegration_LaunchUnknownKeys_WarnAndFailDoctor(t *testing.T) {
	h := newHarness(t)
	body := fmt.Sprintf("[launch.defaults]\nharness = \"claude\"\nallow_dangr = false\n\n[[launch.project]]\nmacth = %q\nmodel = \"opus\"\n", h.cwd)
	if err := os.WriteFile(childConfigPath(h.base), []byte(body), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	stdout, stderr, err := h.exec("which", "--json")
	if err != nil {
		t.Fatalf("launch which --json: %v\nstderr=%s", err, stderr)
	}
	if !json.Valid([]byte(stdout)) {
		t.Fatalf("stdout is not one JSON document: %s", stdout)
	}
	for _, key := range []string{"launch.defaults.allow_dangr", "launch.project.macth"} {
		if !strings.Contains(stderr, key) {
			t.Errorf("launch which stderr does not name %s: %q", key, stderr)
		}
	}

	stdout, _, err = h.exec("doctor", "--json")
	if err == nil {
		t.Fatalf("launch doctor exited 0 with unknown [launch] keys; stdout=%s", stdout)
	}
	var got launchDoctorJSON
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode doctor JSON: %v\n%s", err, stdout)
	}
	failed := false
	for _, c := range got.Checks {
		if c.Name == "config" && c.State == "fail" && strings.Contains(c.Detail, "allow_dangr") {
			failed = true
		}
	}
	if !failed || got.Healthy {
		t.Errorf("doctor checks = %+v healthy=%v, want a failing config check naming allow_dangr", got.Checks, got.Healthy)
	}
}

// TestIntegration_LaunchUnknownKeys_SilentWhenSpelledRight is the control: the
// harness's own valid config draws no unknown-key warning.
func TestIntegration_LaunchUnknownKeys_SilentWhenSpelledRight(t *testing.T) {
	h := newHarness(t)
	_, stderr, err := h.exec("which", "--json")
	if err != nil {
		t.Fatalf("launch which --json: %v\nstderr=%s", err, stderr)
	}
	if strings.Contains(stderr, "unknown key") {
		t.Errorf("launch which warned on a valid config: %q", stderr)
	}
}

// TestIntegration_LaunchUnknownKeys_LegacyMergeNamesTheBackup pins
// forgectl#1743. Merging claunch.conf rewrites [launch] without the keys
// forgectl does not read, so the warning must name the file that still holds
// the misspelled line, not config.toml.
func TestIntegration_LaunchUnknownKeys_LegacyMergeNamesTheBackup(t *testing.T) {
	const line = "allow_dangr = false"
	for _, verb := range []string{"which", "doctor"} {
		t.Run(verb, func(t *testing.T) {
			h := newShadowHarness(t)
			cfgPath := childConfigPath(h.base)
			body, err := os.ReadFile(cfgPath) //nolint:gosec // G304: the harness's own fixture
			if err != nil {
				t.Fatal(err)
			}
			body = append(body, []byte("\n[launch.worker]\n"+line+"\n")...)
			if err := os.WriteFile(cfgPath, body, 0o600); err != nil { //nolint:gosec // G703: as above
				t.Fatal(err)
			}

			stdout, stderr, err := h.exec(verb, "--json")
			if verb == "doctor" && err == nil {
				t.Error("doctor exited 0 on the run that dropped the key")
			}
			after, err := os.ReadFile(cfgPath) //nolint:gosec // G304: as above
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(after), line) {
				t.Fatalf("the merge kept %q; the test proves nothing:\n%s", line, after)
			}
			backup := cfgPath + ".bak"
			kept, err := os.ReadFile(backup) //nolint:gosec // G304: as above
			if err != nil || !strings.Contains(string(kept), line) {
				t.Fatalf("backup = %q, %v; want the misspelled line kept", kept, err)
			}
			out := stdout + stderr
			if !strings.Contains(out, "launch.worker.allow_dangr") || !strings.Contains(out, backup) {
				t.Errorf("%s names neither the key nor %s:\n%s", verb, backup, out)
			}
			if strings.Contains(out, "fix the spelling in config.toml") {
				t.Errorf("%s points at config.toml, which no longer holds the key:\n%s", verb, out)
			}
		})
	}
}

// TestLaunchUnknownKeys_WaiterAfterAPeerMerge: this process read config.toml
// with a misspelled key, then waited while a peer merged claunch.conf and
// rewrote config.toml without it. The warning must not send the operator to
// config.toml for a line that is gone (#1743).
func TestLaunchUnknownKeys_WaiterAfterAPeerMerge(t *testing.T) {
	b := transactionBoundary(t, t.TempDir(), []byte("[defaults]\nmodel = \"sonnet\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"winner\"\nallow_dangr = false\n")
	startup := config.LoadPath(b.ConfigPath)
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"winner\"\n")

	_, _, _, warn := autoMigrateOrWarnLegacyLaunchWithOps(b, startup, peerRetiresSourceWhileWaiting(t))
	if !strings.Contains(warn, "launch.defaults.allow_dangr") || !strings.Contains(warn, "config.toml.bak") {
		t.Errorf("warning = %q, want it to name the key and the backup", warn)
	}
	if strings.Contains(warn, "fix the spelling in config.toml") {
		t.Errorf("warning = %q points at a line config.toml no longer holds", warn)
	}
}

// TestLaunchUnknownKeys_UnwrittenMergeKeepsTheConfigWarning: when the merge
// never replaced config.toml, the misspelled line is still there, so the
// ordinary warning stands.
func TestLaunchUnknownKeys_UnwrittenMergeKeepsTheConfigWarning(t *testing.T) {
	b := transactionBoundary(t, t.TempDir(), []byte("[defaults]\npermission_mode = \"plan\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nmodel = \"opus\"\nallow_dangr = false\n")
	ops := nativeMigrationTxnOps()
	ops.configBackup = func(string, []byte) (string, error) { return "", errors.New("disk full") }

	cfg := config.LoadPath(b.ConfigPath)
	_, _, _, warn := autoMigrateOrWarnLegacyLaunchWithOps(b, cfg, ops)
	if want := cfg.LaunchUnknownKeysWarning(); warn != want || want == "" {
		t.Errorf("warning = %q, want the config.toml warning %q", warn, want)
	}
}

// TestLaunchUnknownKeys_PeerMergedBeforeTheLock: the peer finished before this
// process reached the lock, so the first source check already fails.
func TestLaunchUnknownKeys_PeerMergedBeforeTheLock(t *testing.T) {
	b := transactionBoundary(t, t.TempDir(), []byte("[defaults]\npermission_mode = \"plan\"\n"))
	writeConfigTOML(t, b, "[launch.defaults]\nallow_dangr = false\n")
	startup := config.LoadPath(b.ConfigPath)
	writeConfigTOML(t, b, "[launch.defaults]\npermission_mode = \"plan\"\n")
	if err := os.Remove(b.LegacyPath); err != nil {
		t.Fatal(err)
	}

	_, _, _, warn := autoMigrateOrWarnLegacyLaunch(b, startup)
	if !strings.Contains(warn, "launch.defaults.allow_dangr") || !strings.Contains(warn, "config.toml.bak") || strings.Contains(warn, "fix the spelling in config.toml") {
		t.Errorf("warning = %q, want it to name the key and the backup, not config.toml", warn)
	}
}
