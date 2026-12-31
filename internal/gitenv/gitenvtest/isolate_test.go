package gitenvtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureChildEnv marks the re-exec'd run of TestMainIsolatesAFixture.
const fixtureChildEnv = "FORGECTL_TEST_GITCONFIG_CHILD"

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// TestMainIsolatesAFixture runs this test binary again under a developer's
// configuration that ignores out/, once for each
// place git finds one, and builds a repository there with plain git (#1770).
//
// Mutations that turn it red: drop any one of the three variables
// IsolateConfig sets (its case fails), or stop unsetting
// GIT_CONFIG_PARAMETERS or GIT_CONFIG_COUNT.
func TestMainIsolatesAFixture(t *testing.T) {
	RequireGit(t)
	if os.Getenv(fixtureChildEnv) != "" {
		buildFixture(t)
		return
	}
	for name, set := range map[string]func(t *testing.T, dir string) []string{
		"XDG_CONFIG_HOME/git/ignore": func(t *testing.T, dir string) []string {
			writeConfigFile(t, filepath.Join(dir, "xdg", "git", "ignore"), "out/\n")
			return []string{"XDG_CONFIG_HOME=" + filepath.Join(dir, "xdg")}
		},
		"HOME/.config/git/ignore": func(t *testing.T, dir string) []string {
			writeConfigFile(t, filepath.Join(dir, ".config", "git", "ignore"), "out/\n")
			return []string{"HOME=" + dir, "XDG_CONFIG_HOME="}
		},
		"HOME/.gitconfig": func(t *testing.T, dir string) []string {
			ignore := filepath.Join(dir, "ignore")
			writeConfigFile(t, ignore, "out/\n")
			writeConfigFile(t, filepath.Join(dir, ".gitconfig"), "[core]\n\texcludesFile = "+ignore+"\n")
			return []string{"HOME=" + dir}
		},
		"system config": func(t *testing.T, dir string) []string {
			ignore, system := filepath.Join(dir, "ignore"), filepath.Join(dir, "system")
			writeConfigFile(t, ignore, "out/\n")
			writeConfigFile(t, system, "[core]\n\texcludesFile = "+ignore+"\n")
			return []string{"GIT_CONFIG_SYSTEM=" + system}
		},
		"GIT_CONFIG_PARAMETERS": func(t *testing.T, dir string) []string {
			ignore := filepath.Join(dir, "ignore")
			writeConfigFile(t, ignore, "out/\n")
			return []string{"GIT_CONFIG_PARAMETERS='core.excludesFile'='" + ignore + "'"}
		},
		"GIT_CONFIG_COUNT": func(t *testing.T, dir string) []string {
			ignore := filepath.Join(dir, "ignore")
			writeConfigFile(t, ignore, "out/\n")
			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.excludesFile", "GIT_CONFIG_VALUE_0=" + ignore}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainIsolatesAFixture$", "-test.v") //nolint:gosec // G204: this test binary with fixed arguments
			cmd.Env = append(hostEnv(), fixtureChildEnv+"=1")
			cmd.Env = append(cmd.Env, set(t, t.TempDir())...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("a fixture read the developer's git configuration: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "--- PASS: TestMainIsolatesAFixture") {
				t.Fatalf("the child ran no fixture:\n%s", out)
			}
		})
	}
}

// hostEnv is this process's environment without the variables TestMain set,
// so the child starts where a developer's shell would.
func hostEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch key, _, _ := strings.Cut(kv, "="); key {
		case "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "XDG_CONFIG_HOME":
		default:
			env = append(env, kv)
		}
	}
	return env
}

// buildFixture stages out/x in a new repository and fails when git skipped it.
func buildFixture(t *testing.T) {
	t.Helper()
	repo := t.TempDir()
	writeConfigFile(t, filepath.Join(repo, "out", "x"), "x\n")
	writeConfigFile(t, filepath.Join(repo, "kept"), "x\n")
	var listed string
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"ls-files"}} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...).CombinedOutput() //nolint:gosec // G204: git with fixed arguments
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		listed = string(out)
	}
	if listed != "kept\nout/x\n" {
		t.Fatalf("git ls-files after `git add .` = %q, want kept and out/x", listed)
	}
}

func writeConfigFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
