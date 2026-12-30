// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func executeWithBadTheme(t *testing.T, argv ...string) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", base)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, filepath.Join(base, strings.ToLower(k)))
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
	os.Args, os.Stderr = append([]string{"forgectl-sessions"}, argv...), w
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

func TestExecute_BadThemeUnderJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"sync", "--bogus", "--json"},
		{"sync", "--json", "--bogus"},
		{"last", "repo", "--json=true", "--bogus"},
		{"zzbogus", "--json"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr := executeWithBadTheme(t, argv...)
			var obj map[string]any
			if err := json.Unmarshal([]byte(stderr), &obj); err != nil {
				t.Errorf("stderr = %q, want exactly one JSON object: %v", stderr, err)
			}
		})
	}
}

func TestExecute_BadThemeWarnsWithoutJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"sync", "--bogus"},
		{"sync", "--json=false", "--bogus"},
		{"sync", "--bogus", "--", "--json"},
		{"search", "x", "--project", "--json", "--bogus"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr := executeWithBadTheme(t, argv...)
			if got := strings.Count(stderr, "forgectl-sessions: [theme] ignored: "); got != 1 {
				t.Errorf("stderr = %q, want one theme warning", stderr)
			}
		})
	}
}
