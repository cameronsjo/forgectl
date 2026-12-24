// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package herdrcli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// executeWithBadTheme runs the real Execute with argv over a config.toml whose
// [theme] preset is unknown, and returns what it wrote to stderr. Every argv
// here fails, so nothing is served, moved or left running.
func executeWithBadTheme(t *testing.T, argv ...string) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", base)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, filepath.Join(base, strings.ToLower(k)))
	}
	for _, k := range []string{"HERDR_ENV", "HERDR_SOCKET_PATH", "HERDR_PANE_ID", "HC_TERMINAL_ID"} {
		t.Setenv(k, "")
	}
	t.Chdir(base)
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "forgectl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "forgectl", "config.toml"), []byte("[theme]\npreset = \"neon\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prevArgs, prevStderr := os.Args, os.Stderr
	os.Args, os.Stderr = append([]string{"forgectl-herdr"}, argv...), w
	execErr := Execute(context.Background())
	os.Args, os.Stderr = prevArgs, prevStderr
	_ = w.Close()
	out, _ := io.ReadAll(r)
	_ = r.Close()
	if execErr == nil {
		t.Fatalf("%v: want a failure", argv)
	}
	return string(out)
}

// TestExecute_BadThemeUnderJSON pins that a bad [theme] adds nothing to stderr
// under --json (#1567).
//
// Mutation that turns it red: make themeWarnWriter always return os.Stderr.
func TestExecute_BadThemeUnderJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"organize", "--json"},
		{"organize", "--bogus", "--json"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr := executeWithBadTheme(t, argv...)
			if strings.Contains(stderr, "[theme] ignored") {
				t.Errorf("stderr = %q, want no theme warning", stderr)
			}
		})
	}
}

// TestExecute_BadThemeWarnsWithoutJSON pins that the warning is still printed
// once when --json is not asked for.
func TestExecute_BadThemeWarnsWithoutJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"organize"},
		{"organize", "--json=false"},
		{"organize", "--bogus", "--", "--json"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr := executeWithBadTheme(t, argv...)
			if got := strings.Count(stderr, "forgectl-herdr: [theme] ignored: "); got != 1 {
				t.Errorf("stderr = %q, want one theme warning", stderr)
			}
		})
	}
}
