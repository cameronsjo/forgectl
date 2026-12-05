//go:build unix

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/cameronsjo/forgectl/internal/desk"
	"github.com/cameronsjo/forgectl/internal/termsafe/termsafetest"
)

// writeDone puts a finished item's files in done/.
func writeDone(t *testing.T, h *deskHarness, files map[string]string) {
	t.Helper()
	done := filepath.Join(h.d.Path(), desk.DirDone)
	for name, body := range files {
		p := filepath.Join(done, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A failed script's focus panel shows the last lines of its log, as inert as
// the log view shows them, and keeps the log hint (#1484).
func TestDesk_FailedScriptFocusShowsLogTail(t *testing.T) {
	h := newDeskHarness(t)
	log := "start\n" + termsafetest.Hostile("payload") + "\n\x1b[31merror: CHANGELOG.md has no 0.69.0 section\x1b[0m\nEXIT=1\n"
	writeDone(t, h, map[string]string{
		"03-fail-step.sh":  plainScript("Check the release notes"),
		"03-fail-step.log": log,
	})
	h.scan()
	h.selectItem("03-fail-step")
	view := h.m.View().Content
	termsafetest.AssertInert(t, "focus panel", view)
	got := ansi.Strip(view)
	for _, want := range []string{"log · its last lines", "payload", "error: CHANGELOG.md has no 0.69.0 section", "l to view the log"} {
		if !strings.Contains(got, want) {
			t.Errorf("focus panel lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "EXIT=1") {
		t.Errorf("the runner's EXIT= line is shown:\n%s", got)
	}
}

// A failed batch's focus panel names the failed step above its log's tail.
func TestDesk_FailedBatchFocusNamesFailedStep(t *testing.T) {
	h := newDeskHarness(t)
	status := "id\tstate\trc\tstart\tend\tdeps\n" +
		"build\tok\t0\t1\t2\t-\n" +
		"test\tfailed\t3\t2\t3\tbuild\n" +
		"ship\tskipped\t-\t-\t-\ttest\n"
	writeDone(t, h, map[string]string{
		"09-broken.manifest":     "# WHAT: Checks with a failing test\n# WHY: a test\nbuild -- true\ntest build -- exit 3\nship test -- true\n",
		"09-broken.log":          "[test] \x1b]0;title\x07FAIL: TestThing\nEXIT=1\n",
		"09-broken.d/status.tsv": status,
	})
	h.scan()
	h.selectItem("09-broken")
	view := h.m.View().Content
	termsafetest.AssertInert(t, "focus panel", view)
	got := ansi.Strip(view)
	for _, want := range []string{"failed step test", "FAIL: TestThing", "l to view the log"} {
		if !strings.Contains(got, want) {
			t.Errorf("focus panel lacks %q:\n%s", want, got)
		}
	}
}

// failTail drops blank lines and the EXIT= trailer and keeps the last n.
func TestFailTail(t *testing.T) {
	got := failTail("a\n\nb\r\nc\n\x1b[1md\x1b[0m\n\nEXIT=2\n", 2)
	if strings.Join(got, "|") != "c|d" {
		t.Errorf("failTail = %q, want [c d]", got)
	}
	if got := failTail("", 3); len(got) != 0 {
		t.Errorf("failTail of an empty log = %q", got)
	}
}
