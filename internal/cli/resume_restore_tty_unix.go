// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
)

// stdinTTYName is the device path of the terminal on stdin, or "" when stdin
// is not a terminal device or none matches.
func stdinTTYName() string {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return ""
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	for _, pattern := range []string{"/dev/ttys*", "/dev/pts/*", "/dev/tty[0-9]*"} {
		matches, _ := filepath.Glob(pattern) // a bad pattern is a constant; no match is ""
		for _, m := range matches {
			var dev syscall.Stat_t
			if syscall.Stat(m, &dev) == nil && dev.Rdev == st.Rdev {
				return m
			}
		}
	}
	return ""
}
