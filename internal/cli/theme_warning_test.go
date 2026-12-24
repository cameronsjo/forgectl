// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeBadTheme writes a config.toml with an unknown [theme] preset where
// Execute looks for it, under a scratch $HOME.
func writeBadTheme(t *testing.T) {
	t.Helper()
	isolateJSONContractEnv(t)
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "forgectl")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[theme]\npreset = \"neon\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// executeWithBadTheme is executeCapturingStderr over writeBadTheme's config,
// with the raw argv the flag-error handler reads set to match.
func executeWithBadTheme(t *testing.T, argv ...string) (string, error) {
	t.Helper()
	writeBadTheme(t)
	prev := jsonOSArgs
	jsonOSArgs = func() []string { return argv }
	t.Cleanup(func() { jsonOSArgs = prev })
	return executeCapturingStderr(t, argv...)
}

const themeWarningText = "forgectl: [theme] ignored: "

// TestExecute_BadThemeUnderJSON pins that a bad [theme] adds nothing to stderr
// under --json, so a failing verb still writes exactly one JSON object there
// (#1567).
//
// Mutation that turns it red: make printThemeWarning ignore asksForJSON.
func TestExecute_BadThemeUnderJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"projects", "list", "--bogus", "--json"},
		{"projects", "list", "--json", "--bogus"},
		{"projects", "list", "--json=true", "--bogus"},
		{"zzbogus", "--json"},
		{"projects", "zzbogus", "--json"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr, err := executeWithBadTheme(t, argv...)
			if err == nil {
				t.Fatal("want a failure")
			}
			decodeOneStderrObject(t, stderr)
		})
	}
}

// TestExecute_BadThemeWarnsWithoutJSON pins that the warning is still printed
// once when --json is not asked for: absent, false, after a `--`, or as
// another flag's value.
func TestExecute_BadThemeWarnsWithoutJSON(t *testing.T) {
	for _, argv := range [][]string{
		{"projects", "list", "--bogus"},
		{"projects", "list", "--json=false", "--bogus"},
		{"projects", "list", "--bogus", "--", "--json"},
		{"projects", "list", "--host", "--json", "--bogus"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			stderr, _ := executeWithBadTheme(t, argv...)
			if got := strings.Count(stderr, themeWarningText); got != 1 {
				t.Errorf("stderr = %q, want one %q", stderr, themeWarningText)
			}
		})
	}
}

// TestExecute_DoctorReportsBadThemeUnderJSON pins that dropping the warning
// hides nothing: both doctors still name the bad [theme] in their JSON.
func TestExecute_DoctorReportsBadThemeUnderJSON(t *testing.T) {
	for _, argv := range [][]string{{"doctor", "--json"}, {"launch", "doctor", "--json"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			outFile, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
			if err != nil {
				t.Fatal(err)
			}
			prev := os.Stdout
			os.Stdout = outFile
			stderr, _ := executeWithBadTheme(t, argv...)
			os.Stdout = prev
			_ = outFile.Close()
			raw, err := os.ReadFile(outFile.Name())
			if err != nil {
				t.Fatal(err)
			}
			stdout := string(raw)
			if !strings.Contains(stdout, "neon") || !strings.Contains(stdout, "theme") {
				t.Errorf("stdout = %q, want the bad [theme] reported", stdout)
			}
			if strings.Contains(stderr, themeWarningText) {
				t.Errorf("stderr = %q, want no theme warning", stderr)
			}
		})
	}
}
