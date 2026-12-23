// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

// Package fangsafetest holds the both-paths check the fang-rendering plugin
// binaries share in their tests (#1152, #1567), so the check cannot drift
// between forgectl-herdr and forgectl-docs.
package fangsafetest

import (
	"os"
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
// silent error draws no frame, and an error draws the styled frame. It checks
// plain output and truecolor output, so a palette that reached only one path
// fails too.
//
// Neither run has a terminal on stdout, so fang asks nothing and both paths
// must resolve the same colors. A real answer from a terminal may change
// fang's path; that is the theme tests' subject.
func AssertProbeFreePathMatchesFang(t *testing.T, run Run) {
	t.Helper()
	noTerminalStdout(t)
	for _, c := range []struct {
		name  string
		env   map[string]string
		color bool
	}{
		{"no color", map[string]string{"NO_COLOR": "1", "CLICOLOR_FORCE": ""}, false},
		{"truecolor", map[string]string{"NO_COLOR": "", "CLICOLOR_FORCE": "1", "COLORTERM": "truecolor", "TERM": "xterm-256color"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			assertPathsMatch(t, run, c.color)
		})
	}
}

// truecolorSGR is in every truecolor escape, foreground (38;2;) or background
// (48;2;).
const truecolorSGR = "8;2;"

func assertPathsMatch(t *testing.T, run Run, color bool) {
	t.Helper()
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
		// Without this, a mode that failed to turn color on would compare two
		// plain frames and pass.
		if args[0] == "--help" || args[0] == "fail" {
			if got := strings.Contains(safeOut+safeErr, truecolorSGR); got != color {
				t.Errorf("%v: colored = %v, want %v: %q", args, got, color, safeOut+safeErr)
			}
		}
	}
	if _, errOut, code := run(t, true, "silent"); errOut != "" || code != 3 {
		t.Errorf("silent: stderr %q, exit %d; want no frame and exit 3", errOut, code)
	}
	if _, errOut, code := run(t, true, "fail"); code != 1 || !strings.Contains(errOut, "It broke") {
		t.Errorf("fail: stderr %q, exit %d; want the error frame and exit 1", errOut, code)
	}
}

// noTerminalStdout points os.Stdout at the null device for the test. fang
// checks os.Stdout, not the command's writer, and `go test` run in one
// package's directory from a terminal hands the test that terminal.
func noTerminalStdout(t *testing.T) {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open the null device: %v", err)
	}
	prev := os.Stdout
	os.Stdout = null
	t.Cleanup(func() {
		os.Stdout = prev
		_ = null.Close()
	})
}
