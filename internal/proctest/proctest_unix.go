//go:build unix

// Package proctest is a shared test helper: process checks for tests that
// start and stop child processes. It builds only on unix, so importers need a
// unix build tag.
package proctest

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Running reports whether pid is a live process. A stopped child whose parent
// has exited is reparented to PID 1, and where PID 1 does not reap orphans (a
// container or VM init without a reaper) it stays a zombie that kill(pid, 0)
// still finds. On Linux a zombie therefore counts as stopped.
func Running(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true // no procfs (macOS), where kill(pid, 0) is the whole answer
	}
	// The state field follows the parenthesized command name, which can itself hold ')'.
	s := string(stat)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}
