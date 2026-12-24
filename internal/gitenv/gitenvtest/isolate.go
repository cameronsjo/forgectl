package gitenvtest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// configHomeEnv carries Main's directory to a test binary a test starts
// again. Such a child may be killed by a signal, which would leave behind a
// directory of its own.
const configHomeEnv = "FORGECTL_TEST_CONFIG_HOME"

// Main runs m with the developer's git configuration shut out (see
// IsolateConfig) and returns the exit code. A package whose tests build real
// repositories calls it from TestMain, so the fixtures and the code under
// test read the same configuration on every machine:
//
//	func TestMain(m *testing.M) { os.Exit(gitenvtest.Main(m)) }
//
// A package with a TestMain of its own calls IsolateConfig there instead.
func Main(m *testing.M) int {
	if dir := os.Getenv(configHomeEnv); dir != "" {
		if err := IsolateConfig(dir); err != nil {
			panic(err.Error())
		}
		return m.Run()
	}
	dir, err := os.MkdirTemp("", "forgectl-gitconfig-*")
	if err != nil {
		panic("create an empty config home: " + err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := IsolateConfig(dir); err != nil {
		panic(err.Error())
	}
	if err := os.Setenv(configHomeEnv, dir); err != nil {
		panic("name the config home for child runs: " + err.Error())
	}
	return m.Run()
}

// IsolateConfig points this process, and every git it starts, away from the
// developer's git configuration: the global and system config files, config
// injected through the environment, and the files git finds under
// $XDG_CONFIG_HOME. configHome becomes XDG_CONFIG_HOME; pass an empty
// or missing directory that is not removed before the tests end.
//
// GIT_CONFIG_GLOBAL alone is not enough. With core.excludesFile unset, git
// still reads $XDG_CONFIG_HOME/git/ignore, or ~/.config/git/ignore without
// that variable, so a developer who ignores "out/" there makes a fixture's
// `git add .` skip out/ (#1770). git/attributes beside it works the same way.
//
// XDG_CONFIG_HOME also moves other tools' settings. On Linux the go command
// keeps `go env -w` values there (GOPROXY, GOPRIVATE), so GOENV is pinned to
// the developer's file first, for the tests that run go.
//
// It sets the process environment, so call it from TestMain, before any test
// runs. A test that needs a global config of its own still sets
// GIT_CONFIG_GLOBAL with t.Setenv.
func IsolateConfig(configHome string) error {
	if os.Getenv("GOENV") == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			if err := os.Setenv("GOENV", filepath.Join(dir, "go", "env")); err != nil {
				return fmt.Errorf("isolate git config: %w", err)
			}
		}
	}
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"XDG_CONFIG_HOME":     configHome,
	} {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("isolate git config: %w", err)
		}
	}
	for _, key := range []string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"} {
		if err := os.Unsetenv(key); err != nil {
			return fmt.Errorf("isolate git config: %w", err)
		}
	}
	return nil
}
