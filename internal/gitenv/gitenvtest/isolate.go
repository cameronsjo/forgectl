package gitenvtest

import (
	"fmt"
	"os"
	"testing"
)

// Main runs m with the developer's git configuration shut out (see
// IsolateConfig) and returns the exit code. A package whose tests build real
// repositories calls it from TestMain, so the fixtures and the code under
// test read the same configuration on every machine:
//
//	func TestMain(m *testing.M) { os.Exit(gitenvtest.Main(m)) }
//
// A package with a TestMain of its own calls IsolateConfig there instead.
func Main(m *testing.M) int {
	dir, err := os.MkdirTemp("", "forgectl-gitconfig-*")
	if err != nil {
		panic("create an empty config home: " + err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := IsolateConfig(dir); err != nil {
		panic(err.Error())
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
// It sets the process environment, so call it from TestMain, before any test
// runs. A test that needs a global config of its own still sets
// GIT_CONFIG_GLOBAL with t.Setenv.
func IsolateConfig(configHome string) error {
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
