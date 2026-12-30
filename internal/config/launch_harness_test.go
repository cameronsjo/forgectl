package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

const harnessBody = `[launch.harnesses.mycli]
default_args = ["--sandbox"]
passthrough_subcommands = ["mcp"]
print_flags = ["-p"]
model_args = ["--model", "{value}"]
[launch.harnesses.mycli.permission_modes]
plan = ["--mode", "plan"]
`

func TestLaunchHarnesses_Decode(t *testing.T) {
	cfg, err := DecodeStrict([]byte(harnessBody))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Launch.IsZero() {
		t.Error("a config with only [launch.harnesses.*] must not be zero")
	}
	if keys := cfg.LaunchUnknownKeys(); len(keys) != 0 {
		t.Errorf("unknown keys = %v, want none", keys)
	}
	want := LaunchHarness{
		DefaultArgs: []string{"--sandbox"}, PassthroughSubcommands: []string{"mcp"}, PrintFlags: []string{"-p"},
		ModelArgs: []string{"--model", "{value}"}, PermissionModes: map[string][]string{"plan": {"--mode", "plan"}},
	}
	if got := cfg.Launch.Harnesses["mycli"]; !reflect.DeepEqual(got, want) {
		t.Errorf("mycli = %+v, want %+v", got, want)
	}
}

// A harness table picks a program and its arguments, so a file others can
// write is refused for it even with no bin set.
func TestLaunchHarnesses_FileTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the owner and mode check needs a Unix stat")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(harnessBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPath(path).Launch.Harnesses["mycli"].FileError(); err != nil {
		t.Errorf("a private file was refused: %v", err)
	}
	if err := os.Chmod(path, 0o660); err != nil { //nolint:gosec // G302: the test needs a loose mode to prove it is refused
		t.Fatal(err)
	}
	if LoadPath(path).Launch.Harnesses["mycli"].FileError() == nil {
		t.Error("LoadPath trusted a group-writable file")
	}
	cfg, _ := describeFile(path)
	if cfg.Launch.Harnesses["mycli"].FileError() == nil {
		t.Error("describeFile dropped the verdict a launch would refuse on")
	}
}
