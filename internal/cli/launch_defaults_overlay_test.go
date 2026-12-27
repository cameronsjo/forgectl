package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

func writeSynced(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "launch-defaults.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOverlaySyncedDefaults_FillsAndLocalWins(t *testing.T) {
	src := writeSynced(t, "[launch.defaults]\nmodel = \"opus\"\neffort = \"high\"\n")
	// Local sets effort but not model; model is filled from the synced file,
	// effort keeps the local value.
	lc := config.LaunchConfig{DefaultsSource: src, Defaults: config.LaunchDefaults{Effort: "low"}}
	got := overlaySyncedDefaults(lc)
	if got.Defaults.Model != "opus" {
		t.Errorf("model: got %q, want opus (filled from synced)", got.Defaults.Model)
	}
	if got.Defaults.Effort != "low" {
		t.Errorf("effort: got %q, want low (local wins)", got.Defaults.Effort)
	}
}

func TestOverlaySyncedDefaults_PerHarnessBlockFilled(t *testing.T) {
	src := writeSynced(t, "[launch.defaults.agy]\nmodel = \"Gemini Carbon (High)\"\neffort = \"high\"\n")
	lc := config.LaunchConfig{DefaultsSource: src}
	got := overlaySyncedDefaults(lc)
	if got.Defaults.Agy == nil || got.Defaults.Agy.Model != "Gemini Carbon (High)" {
		t.Errorf("agy block not filled from synced file: %+v", got.Defaults.Agy)
	}
}

func TestOverlaySyncedDefaults_MissingFileIsSilent(t *testing.T) {
	lc := config.LaunchConfig{DefaultsSource: filepath.Join(t.TempDir(), "does-not-exist.toml"), Defaults: config.LaunchDefaults{Model: "sonnet"}}
	got := overlaySyncedDefaults(lc)
	if got.Defaults.Model != "sonnet" {
		t.Errorf("a missing synced file must leave config untouched, got model %q", got.Defaults.Model)
	}
}

func TestOverlaySyncedDefaults_NoSourceIsNoop(t *testing.T) {
	lc := config.LaunchConfig{Defaults: config.LaunchDefaults{Model: "sonnet"}}
	if got := overlaySyncedDefaults(lc); got.Defaults.Model != "sonnet" {
		t.Errorf("no defaults_source should change nothing, got %q", got.Defaults.Model)
	}
}
