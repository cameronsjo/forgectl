package config

import "testing"

// load reads the config file at the path this environment resolves.
func load(t *testing.T) Config {
	t.Helper()
	path, err := ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	return LoadPath(path)
}
