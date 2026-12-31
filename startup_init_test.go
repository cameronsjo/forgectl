package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// runewidthInit matches go-runewidth's line in a GODEBUG=inittrace=1 trace and
// captures how long its package init took.
var runewidthInit = regexp.MustCompile(`(?m)^init github\.com/mattn/go-runewidth @\S+ ms, (\S+) ms clock`)

// TestRunewidthInitIsLazy keeps go-runewidth v0.0.26 and v0.0.27 out of the
// binary. Those releases fill a 2 MB width table in package init, which added
// about 25 ms to every forgectl command, --version included (forgectl#1512).
// Other releases fill it on first use, or have no such table.
//
// The module is indirect, so another dependency can move it. The test measures
// the init instead of comparing versions, so it also catches a later release
// that does the work eagerly again. It re-runs this test binary, which links
// the same packages as forgectl, and keeps the fastest of five runs so a busy
// machine does not fail it: a lazy init takes well under 0.1 ms.
func TestRunewidthInitIsLazy(t *testing.T) {
	const limit = 5 * time.Millisecond

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	fastest := time.Duration(-1)
	for range 5 {
		// -test.run matches nothing: only package init matters.
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^$") //nolint:gosec // G204: re-runs this test binary
		cmd.Env = append(os.Environ(), "GODEBUG=inittrace=1")
		var trace strings.Builder
		cmd.Stderr = &trace
		if err := cmd.Run(); err != nil {
			t.Fatalf("re-run the test binary: %v\n%s", err, trace.String())
		}
		m := runewidthInit.FindStringSubmatch(trace.String())
		if m == nil {
			t.Fatalf("no go-runewidth line in the init trace; if forgectl no longer links it, delete this test\n%s", trace.String())
		}
		took, err := time.ParseDuration(m[1] + "ms")
		if err != nil {
			t.Fatalf("parse init time %q: %v", m[1], err)
		}
		if fastest < 0 || took < fastest {
			fastest = took
		}
	}
	if fastest > limit {
		t.Errorf("go-runewidth's package init took %v at best, want under %v: every forgectl command pays this at startup", fastest, limit)
	}
}
