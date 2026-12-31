package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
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
