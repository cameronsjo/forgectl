package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// bufCmd returns a cobra command whose stdout and stderr are captured.
func bufCmd() (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	cmd := &cobra.Command{}
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	return cmd, &out, &errb
}

func TestExpandDefaultsSource(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home dir: %v", err)
	}
	cases := map[string]string{
		"~":            home,
		"~/forge.toml": filepath.Join(home, "forge.toml"),
		"/abs/path":    "/abs/path",
		"rel/path":     "rel/path",
		"":             "",
	}
	for in, want := range cases {
		if got := expandDefaultsSource(in); got != want {
			t.Errorf("expandDefaultsSource(%q) = %q, want %q", in, got, want)
		}
	}
}

// writeLive writes a live config.toml with the given [launch] defaults_source
// and points config.ConfigPath() at it, and returns the config.toml path.
// config.ConfigPath() goes through os.UserConfigDir() — $HOME/.config on Linux
// but $HOME/Library/Application Support on darwin, which ignores
// XDG_CONFIG_HOME — so redirect via HOME and ask UserConfigDir where that lands.
func writeLive(t *testing.T, dir, defaultsSource string) string {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", "")
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	cfgDir := filepath.Join(base, "forgectl")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatalf("make config dir: %v", err)
	}
	livePath := filepath.Join(cfgDir, "config.toml")
	body := "[launch]\n"
	if defaultsSource != "" {
		body += "defaults_source = \"" + defaultsSource + "\"\n"
	}
	if err := os.WriteFile(livePath, []byte(body), 0o600); err != nil {
		t.Fatalf("seed live config: %v", err)
	}
	return livePath
}

func TestWriteLaunchDefault_MirrorsToSource(t *testing.T) {
	dir := t.TempDir()
	// Parent of the source does not exist yet: the write must create it.
	source := filepath.Join(dir, "synced", "launch-defaults.toml")
	livePath := writeLive(t, dir, source)

	cmd, out, _ := bufCmd()
	if err := runLaunchDefaultSet(cmd, "effort", "high"); err != nil {
		t.Fatalf("set effort: %v", err)
	}

	live, err := os.ReadFile(livePath) //nolint:gosec // G304: reads a temp file the test just wrote
	if err != nil {
		t.Fatalf("read live: %v", err)
	}
	if !strings.Contains(string(live), "effort = \"high\"") {
		t.Errorf("live config missing effort:\n%s", live)
	}
	src, err := os.ReadFile(source) //nolint:gosec // G304: reads a temp file the test just wrote
	if err != nil {
		t.Fatalf("source file was not created: %v", err)
	}
	if !strings.Contains(string(src), "[launch.defaults]") || !strings.Contains(string(src), "effort = \"high\"") {
		t.Errorf("source file missing the mirrored block:\n%s", src)
	}
	if !strings.Contains(out.String(), "Also wrote the shared default to") {
		t.Errorf("stdout did not report the mirror:\n%s", out.String())
	}
	if strings.Contains(out.String(), "not synced") {
		t.Errorf("stdout should not print the per-machine note when a source is configured:\n%s", out.String())
	}
}

func TestWriteLaunchDefault_NoSourceKeepsPerMachineNote(t *testing.T) {
	dir := t.TempDir()
	writeLive(t, dir, "")

	cmd, out, _ := bufCmd()
	if err := runLaunchDefaultSet(cmd, "effort", "high"); err != nil {
		t.Fatalf("set effort: %v", err)
	}

	if !strings.Contains(out.String(), "not synced") {
		t.Errorf("expected the per-machine note with no source configured:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Also wrote the shared default") {
		t.Errorf("should not report a mirror with no source configured:\n%s", out.String())
	}
}

func TestWriteLaunchDefault_MirrorsPerHarness(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "launch-defaults.toml")
	livePath := writeLive(t, dir, source)

	cmd, _, _ := bufCmd()
	if err := runLaunchDefaultSetHarness(cmd, "agy", "model", "Gemini Carbon (High)"); err != nil {
		t.Fatalf("set agy model: %v", err)
	}

	for _, p := range []string{livePath, source} {
		raw, err := os.ReadFile(p) //nolint:gosec // G304: reads a temp file the test just wrote
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(string(raw), "[launch.defaults.agy]") || !strings.Contains(string(raw), "Gemini Carbon (High)") {
			t.Errorf("%s missing the per-harness block:\n%s", p, raw)
		}
	}
}
