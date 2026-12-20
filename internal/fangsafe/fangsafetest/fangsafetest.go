// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package fangsafetest holds the both-paths check the fang-rendering plugin
// binaries share in their tests (#1152, #1567), so the check cannot drift
// between forgectl-tmux, forgectl-herdr and forgectl-docs.
package fangsafetest

import (
	"strings"
	"testing"
)

// Run runs the binary's root through its fangsafe.Execute call with the probe
// policy forced to unsafe, and returns stdout, stderr and the exit code. The
// root carries two extra subcommands: "fail", which returns
// errors.New("it broke"), and "silent", which returns the package's silent
// coded error with exit code 3.
type Run func(t *testing.T, unsafe bool, args ...string) (stdout, stderr string, code int)

// AssertProbeFreePathMatchesFang pins that skipping fang's background query
// changes no frame: --help, --version, an error frame and a silent coded
// error read and exit the same on fang's path and the probe-free path, a
// silent error draws no frame, and an error draws the styled frame.
func AssertProbeFreePathMatchesFang(t *testing.T, run Run) {
	t.Helper()
	t.Setenv("NO_COLOR", "1")
	for _, args := range [][]string{{"--help"}, {"--version"}, {"fail"}, {"silent"}} {
		fangOut, fangErr, fangCode := run(t, false, args...)
		safeOut, safeErr, safeCode := run(t, true, args...)
		if fangOut != safeOut || fangErr != safeErr || fangCode != safeCode {
			t.Errorf("%v: fang path (%q, %q, %d) != probe-free path (%q, %q, %d)",
				args, fangOut, fangErr, fangCode, safeOut, safeErr, safeCode)
		}
		if fangOut+fangErr == "" && args[0] != "silent" {
			t.Errorf("%v: no output on either path", args)
		}
	}
	if _, errOut, code := run(t, true, "silent"); errOut != "" || code != 3 {
		t.Errorf("silent: stderr %q, exit %d; want no frame and exit 3", errOut, code)
	}
	if _, errOut, code := run(t, true, "fail"); code != 1 || !strings.Contains(errOut, "It broke") {
		t.Errorf("fail: stderr %q, exit %d; want the error frame and exit 1", errOut, code)
	}
}
