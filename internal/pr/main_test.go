package pr

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// TestMain gives every test in this package a host where Claude Code's
// sandbox is available and the installed claude accepts the reviewer's
// settings, so a test about something else never depends on
// whether the machine running it has bubblewrap installed. It swaps the
// probe's inputs rather than the probe: claudeSandboxSupported itself still
// runs on every dispatch, and TestClaudeSandboxSupported drives its platform
// table directly. Likewise claudeAcceptsReviewSettings runs on every dispatch
// against healthyClaudeProbe, and reviewaccept_test.go drives its refusals.
func TestMain(m *testing.M) {
	sandboxGOOS = "linux"
	sandboxLookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
	claudeProbe = healthyClaudeProbe
	os.Exit(runInPrivateTempRoot(m))
}

// runInPrivateTempRoot runs m with the OS temp root pointed at a fresh dir,
// then removes it. Review workspaces, and the private temp and settings dirs
// a Claude launch makes beside each (forgectl#907), land under the temp root,
// and not every test tears its workspace down. The settings dir is left 0500,
// so removal makes every dir writable first.
func runInPrivateTempRoot(m *testing.M) int {
	root, err := os.MkdirTemp("", "forgectl-prtest-*")
	if err != nil {
		panic("create temp root: " + err.Error())
	}
	defer func() {
		unsealTestTree(root)
		_ = os.RemoveAll(root)
	}()
	// The credential denies follow the links in the home directory's stores,
	// so give every test an empty home instead of the developer's.
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		panic("create the test home: " + err.Error())
	}
	credentialHome = func() (string, error) { return home, nil }
	if err := os.Setenv("TMPDIR", root); err != nil {
		panic("set TMPDIR: " + err.Error())
	}
	if err := gitenvtest.IsolateConfig(filepath.Join(root, "config")); err != nil {
		panic(err.Error())
	}
	// A review's private temp dir must stay short (claudeTmpDirMax), and the
	// root above is too long for it, so it falls back to reviewShortTmpBase:
	// a short dir of the run's own rather than the real /tmp.
	// Its name is kept to 4 bytes, so a 10-digit workspace suffix still fits.
	if reviewShortTmpBase != "" {
		short, err := makeShortTestBase(reviewShortTmpBase)
		if err != nil {
			panic("create the short temp base: " + err.Error())
		}
		reviewShortTmpBase = short
		defer func() {
			unsealTestTree(short)
			_ = os.RemoveAll(short)
		}()
	}
	return m.Run()
}

// makeShortTestBase makes a fresh 0700 dir in base named "p" plus 3 random
// characters, retrying past names that exist.
func makeShortTestBase(base string) (string, error) {
	for range 256 {
		var b [3]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = reviewTmpAlphabet[int(b[i])%len(reviewTmpAlphabet)]
		}
		dir := filepath.Join(base, "p"+string(b[:]))
		if err := os.Mkdir(dir, 0o700); errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			return "", err
		}
		return dir, nil
	}
	return "", fmt.Errorf("no free short test base name in %q", base)
}

// healthyClaudeProbe answers the dispatch-time checks as a current claude
// that accepts every document but the negative control would.
func healthyClaudeProbe(_ context.Context, _, _ string, _ []string, args ...string) (string, error) {
	return fakeClaudeAnswer("2.1.285 (Claude Code)", false, args), nil
}

// fakeClaudeAnswer is what a claude printing version answers to args: that
// for --version, and for doctor a report that lists the negative control
// under "Invalid settings", and every other document too when rejectAll.
func fakeClaudeAnswer(version string, rejectAll bool, args []string) string {
	if len(args) == 1 && args[0] == "--version" {
		return version
	}
	doc := ""
	for i, a := range args {
		if a == "--settings" && i+1 < len(args) {
			doc = args[i+1]
		}
	}
	return doctorReport(doctorClosingNew, doc == doctorNegativeControl || (rejectAll && doc != ""))
}

// The closing line of `claude doctor`'s report, as 2.1.285 and as 2.1.337 to
// 2.1.346 print it.
const (
	doctorClosingOld = "For a full setup checkup that can also fix issues, run /doctor in a Claude Code session."
	doctorClosingNew = "For a full setup checkup that can also fix issues, run /doctor in a Claude Code session on this machine."
)

// doctorReport is a whole `claude doctor` report ending in closing, with an
// "Invalid settings" block when rejects. The layout, including the sections
// that follow the block, was captured from 2.1.346 and shortened.
func doctorReport(closing string, rejects bool) string {
	report := "Claude Code doctor\n\nRunning: native (2.1.346)\nPlatform: darwin-arm64\n\n" +
		"API connectivity\n- API (api.anthropic.com): answered HTTP 200 in 131 ms\n\n"
	if rejects {
		report += "Invalid settings\n- /tmp/claude-settings-x.json \u203a sandbox.enabled: Expected boolean, but received string\n" +
			"  Suggested fix: Use true or false without quotes.\n\n"
	}
	return report + "Remote Control\nControl this session from claude.ai/code or the Claude mobile app\n\n" +
		"No installation issues found.\n\n" + closing + "\n"
}

// unsealTestTree makes every dir under root writable again, best effort, so
// RemoveAll can empty a sealed settings dir without root.
func unsealTestTree(root string) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700) //nolint:gosec // G302: a dir needs its search bit to be emptied; 0700 is owner-only
		}
		return nil
	})
}
