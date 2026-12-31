package tui

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

// The truecolor golden catches a chrome or color regression a bubbles, bubbletea
// or lipgloss bump, or a palette change, would otherwise ship.
//
// Rendering is forced to truecolor so the goldens carry real SGR sequences. A
// golden captured under the test binary's default (no TTY → no color) would be
// plain text, and a palette change would slip through it silently.
var updateGolden = flag.Bool("update", false, "rewrite the .golden files from the current render")

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	// name is a literal from the test functions in this package, never external
	// input, and the path is rooted at this package's own testdata dir.
	path := filepath.Join("testdata", name+".golden")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatalf("create testdata: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // G304: path is testdata/<literal>.golden, not caller-supplied
	if err != nil {
		t.Fatalf("read golden %s (capture it with `go test ./internal/tui -run Golden -update`): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("render drifted from %s\n--- want ---\n%q\n--- got ---\n%q", path, want, got)
	}
}

func TestGoldenHub(t *testing.T) {
	forceTrueColor(t)
	assertGolden(t, "hub_truecolor", frameModel(80, 24).View().Content)
}
