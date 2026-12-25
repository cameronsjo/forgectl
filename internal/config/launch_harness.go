package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
)

// LaunchHarness is one [launch.harnesses.<name>] table: an agent CLI forgectl
// has no built-in adapter for, and how a launch profile becomes its arguments
// (#1543). internal/launch/customharness.go validates it and builds the argv.
type LaunchHarness struct {
	// Bin is the binary: absolute, or starting with ~/. Empty means the
	// harness name on $PATH.
	Bin string `toml:"bin,omitempty"`
	// DefaultArgs start every session's arguments.
	DefaultArgs []string `toml:"default_args,omitempty"`
	// PassthroughSubcommands are first arguments that start no session, so
	// they reach the harness with nothing added.
	PassthroughSubcommands []string `toml:"passthrough_subcommands,omitempty"`
	// PrintFlags select a non-interactive run, which gets only
	// DefaultArgs and the permission mode's arguments.
	PrintFlags []string `toml:"print_flags,omitempty"`
	// ModelArgs, EffortArgs and AddDirArgs are templates; "{value}" becomes
	// the profile's value. AddDirArgs repeats for each directory.
	ModelArgs  []string `toml:"model_args,omitempty"`
	EffortArgs []string `toml:"effort_args,omitempty"`
	AddDirArgs []string `toml:"add_dir_args,omitempty"`
	// PermissionModes maps a profile permission_mode to the arguments that
	// select it. A mode with no entry refuses the launch; an empty list passes
	// nothing.
	PermissionModes map[string][]string `toml:"permission_modes,omitempty"`

	// fileTrust is why the file that declared this harness cannot be trusted
	// to choose a program and its arguments. Unexported, so the decoder leaves
	// it alone.
	fileTrust error
}

// ErrHarnessSource is the verdict on a harness table that does not match the
// config.toml read at startup, so nothing judged who could have written it.
var ErrHarnessSource = errors.New("this harness is not the one config.toml held when forgectl started; run the command again")

// FileError says why the file this harness came from cannot be trusted to
// choose what to run, by the same rule as LaunchDefaults.BinaryFileError. It
// covers the whole table: a name found on $PATH plus default_args chooses a
// command as much as bin does.
func (h LaunchHarness) FileError() error { return h.fileTrust }

// CheckHarnessFile refuses a config file others can write when lc, its
// [launch] section, declares a harness. Every writer replaces config.toml with a private file,
// so rewriting such a file would make its harnesses trusted at the next load.
func CheckHarnessFile(path string, lc LaunchConfig) error {
	if len(lc.Harnesses) == 0 {
		return nil
	}
	_, trust, err := readPathTrust(path)
	if err != nil {
		return err
	}
	if trust != nil {
		return fmt.Errorf("not rewriting a config that declares [launch.harnesses] and that others can write: %w", trust)
	}
	return nil
}

// setFileTrust records one file's verdict on every key in lc that can choose
// what to run.
func (lc *LaunchConfig) setFileTrust(trust error) {
	lc.Defaults.binaryTrust = binaryTrust{trust, trust, trust, trust}
	for name, h := range lc.Harnesses {
		h.fileTrust = trust
		lc.Harnesses[name] = h
	}
}

// harnessesWithTrustFrom is WithBinaryTrustFrom for the harness tables: one
// equal to base's takes base's verdict, any other has no known source and is
// refused.
func harnessesWithTrustFrom(own, base map[string]LaunchHarness) map[string]LaunchHarness {
	out := maps.Clone(own)
	for name, h := range out {
		if h.fileTrust != nil {
			continue
		}
		b, ok := base[name]
		trust := b.fileTrust
		b.fileTrust = nil
		if !ok || !reflect.DeepEqual(h, b) {
			trust = ErrHarnessSource
		}
		h.fileTrust = trust
		out[name] = h
	}
	return out
}
