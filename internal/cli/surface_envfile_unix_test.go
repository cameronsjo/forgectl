//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/launch"
)

const envFileCanary = "canary-3f9a"

func writeEnvFile(t *testing.T, text string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.env")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadCredentialEnv(t *testing.T) {
	path := writeEnvFile(t, "# run\n\nexport RUN_TOKEN='a b#c'\nTASK_URL=http://127.0.0.1:1/x\n", 0o400)
	got, err := readCredentialEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["RUN_TOKEN"] != "a b#c" || got["TASK_URL"] != "http://127.0.0.1:1/x" {
		t.Errorf("vars = %q", got)
	}
	if got, err := readCredentialEnv(""); got != nil || err != nil {
		t.Errorf("no file: %q, %v", got, err)
	}

	for name, tc := range map[string]struct{ text, want string }{
		"bare secret":    {"A=1\n" + envFileCanary + "\n", "line 2 is not a KEY=value line"},
		"open quote":     {"A=1\nB=\"" + envFileCanary + "\nC=2\n", "line 2 is not a KEY=value line"},
		"refused name":   {"A=\"x\ny\"\nCADENCE_BYPASS=" + envFileCanary + "\n", "line 3"},
		"set twice":      {"A=" + envFileCanary + "\nA=2\n", "line 2 sets A again"},
		"NUL":            {"A=" + envFileCanary + "\x00\n", "NUL"},
		"not UTF-8":      {"A=" + envFileCanary + "\xe9\n", "not UTF-8"},
		"nothing set":    {"# A=" + envFileCanary + "\n", "sets no variable"},
		"over the bound": {"A=" + envFileCanary + strings.Repeat("x", maxEnvFileBytes) + "\n", "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readCredentialEnv(writeEnvFile(t, tc.text, 0o600))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), envFileCanary) {
				t.Errorf("the error carries the file's text: %v", err)
			}
		})
	}
}

func TestOpenPrivateFileRefusals(t *testing.T) {
	good := writeEnvFile(t, "A=1\n", 0o600)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	hardBase := writeEnvFile(t, "A=1\n", 0o600)
	hardLink := filepath.Join(t.TempDir(), "hard.env")
	if err := os.Link(hardBase, hardLink); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ path, want string }{
		"group can read": {writeEnvFile(t, "A=1\n", 0o640), "chmod 600"},
		"others can":     {writeEnvFile(t, "A=1\n", 0o604), "chmod 600"},
		"symlink":        {link, "symlink"},
		"hardlink":       {hardLink, "hard links"},
		"FIFO":           {fifo, "not a regular file"},
		"directory":      {t.TempDir(), "not a regular file"},
		"missing":        {filepath.Join(t.TempDir(), "none"), "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := openPrivateFile(tc.path)
			if err == nil {
				_ = f.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	st := unix.Stat_t{Mode: unix.S_IFREG | 0o600, Uid: 7}
	if err := checkPrivateStat(&st, 8); err == nil || !strings.Contains(err.Error(), "another user") {
		t.Errorf("another user's file: %v", err)
	}
}

// Every launch that is not a --worktree worker refuses --env-file, and a file
// forgectl refuses stops a worker launch before it writes anything.
func TestSurfaceLaunchEnvFileRefusals(t *testing.T) {
	top := dryRunRepo(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv(launch.DrainWorkerEnv, "")
	good := writeEnvFile(t, "RUN_TOKEN=x\n", 0o600)
	brief := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(brief, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"plain launch": {[]string{"--env-file", good}, "needs --worktree"},
		"handoff":      {[]string{"--env-file", good, "--brief", "@" + brief}, "needs --worktree"},
		"read-only":    {[]string{"--env-file", good, "--read-only"}, "needs --worktree"},
		"empty value":  {[]string{"--env-file", "", "--worktree", "feat/x"}, "--env-file is empty"},
		"loose mode":   {[]string{"--env-file", writeEnvFile(t, "RUN_TOKEN=x\n", 0o644), "--worktree", "feat/x"}, "chmod 600"},
	} {
		t.Run(name, func(t *testing.T) {
			before := repoSnapshot(t, top)
			_, _, err := runLaunchCmd(t, dryRunDeps(t), append([]string{top, "--surface", "hc", "--name", "x"}, tc.args...)...)
			if ExitCode(err) != exitUsage || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("exit %d, err %v; want exit 2 and %q", ExitCode(err), err, tc.want)
			}
			if after := repoSnapshot(t, top); after != before {
				t.Errorf("the refused launch changed the repo:\n%s\n%s", before, after)
			}
			if entries, _ := os.ReadDir(state); len(entries) != 0 {
				t.Errorf("the refused launch wrote state: %v", entries)
			}
		})
	}
}

// The file's credentials reach the environment the launch builds, and not its
// argv.
func TestEnvFileReachesTheWorkerInvocation(t *testing.T) {
	spec, err := newWorkerSpec(surfaceLaunchOptions{DisplayName: "x", Worktree: "feat/x", Harness: "codex",
		EnvFile: writeEnvFile(t, "RUN_TOKEN="+envFileCanary+"\n", 0o600)}, "")
	if err != nil {
		t.Fatal(err)
	}
	req := spec.request(config.LaunchConfig{Defaults: config.LaunchDefaults{CodexBinaryPath: stubHarness(t)}}, t.TempDir(), nil, nil)
	built, err := buildWorkerInvocation(req, "do it", func() (string, error) { return "", nil }, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(built.Invocation.Env, "RUN_TOKEN"); got != envFileCanary {
		t.Errorf("RUN_TOKEN = %q", got)
	}
	if strings.Contains(strings.Join(built.Invocation.Args, "\n"), envFileCanary) {
		t.Errorf("a credential reached argv: %q", built.Invocation.Args)
	}
}
