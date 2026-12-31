package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const binaryTrustBody = "[launch.defaults]\nbinary_path = \"/x/claude\"\ncodex_binary_path = \"/x/codex\"\npi_binary_path = \"/x/pi\"\nagy_binary_path = \"/x/agy\"\n"

func TestLoadPath_RecordsTheBinaryVerdictForEachHarness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the owner and mode check needs a Unix stat")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(binaryTrustBody), 0o600); err != nil {
		t.Fatal(err)
	}
	d := LoadPath(path).Launch.Defaults
	for _, h := range []string{"claude", "codex", "pi", "agy"} {
		if err := d.BinaryFileError(h); err != nil {
			t.Errorf("%s: 0600 file refused: %v", h, err)
		}
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is refused
		t.Fatal(err)
	}
	d = LoadPath(path).Launch.Defaults
	for _, h := range []string{"claude", "codex", "pi", "agy"} {
		if err := d.BinaryFileError(h); err == nil {
			t.Errorf("%s: a world-writable file was trusted", h)
		}
	}
	if d.BinaryFileError("bogus") != nil {
		t.Error("an unknown harness got a verdict")
	}
	if d.BinaryPath != "/x/claude" || d.CodexBinaryPath != "/x/codex" || d.PiBinaryPath != "/x/pi" || d.AgyBinaryPath != "/x/agy" {
		t.Errorf("the verdict must not stop the decode: %+v", d)
	}
}

func TestDescribe_RecordsTheBinaryVerdict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the owner and mode check needs a Unix stat")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(binaryTrustBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is refused
		t.Fatal(err)
	}
	cfg, _ := describeFile(path)
	if cfg.Launch.Defaults.BinaryFileError("claude") == nil {
		t.Error("the resolved config view dropped the verdict a launch would refuse on")
	}
}
