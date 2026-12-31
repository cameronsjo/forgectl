//go:build linux

package desk

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// adoptOrphans makes this process the reaper for the script's descendants and
// reports whether it took: when the script's shell dies, what it started is
// reparented here instead of to PID 1. A PID 1 that never reaps (a container
// entrypoint, a VM agent) keeps those orphans as zombies, which still count as
// members of the process group, so endGroup would wait out the whole grace
// for processes already dead.
func adoptOrphans() bool {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) == nil
}

// reapOrphans collects every child that has already exited. It waits on any
// child, so no other child of this process may still be un-waited: a
// supervisor calls it only after cmd.Wait has returned for the script, its
// only exec child.
func reapOrphans() {
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		if pid <= 0 || err != nil {
			return
		}
	}
}

// reapGroupOrphans collects the zombie children of this process whose process
// group is in groups, waiting on each by its own pid, never on -1: a batch
// supervisor still has steps running, and each step's exit status belongs to
// that step's cmd.Wait. keep names pids that must not be waited on even when
// their group matches (a step leader whose cmd.Wait has not returned).
//
// The group comes from /proc/<pid>/stat, so a child is touched only while it
// is a zombie in one of the given groups. A stat file that cannot be read is
// skipped: the next call retries it.
func reapGroupOrphans(groups map[int]bool, keep func(pid int) bool) {
	if len(groups) == 0 {
		return
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	self := os.Getpid()
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || keep(pid) {
			continue
		}
		state, ppid, pgrp, ok := procParent(pid)
		if !ok || ppid != self || state != "Z" || !groups[pgrp] {
			continue
		}
		_, _ = unix.Wait4(pid, nil, unix.WNOHANG, nil)
	}
}

// procParent reads pid's state, parent and process group from
// /proc/<pid>/stat.
func procParent(pid int) (state string, ppid, pgrp int, ok bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0, 0, false
	}
	// The command name sits in parentheses and may itself hold spaces or
	// parentheses, so fields are counted from the LAST ')': state, ppid,
	// pgrp, ...
	i := bytes.LastIndexByte(data, ')')
	if i < 0 || i+2 > len(data) {
		return "", 0, 0, false
	}
	fields := strings.Fields(string(data[i+2:]))
	if len(fields) < 3 {
		return "", 0, 0, false
	}
	ppid, perr := strconv.Atoi(fields[1])
	pgrp, gerr := strconv.Atoi(fields[2])
	if perr != nil || gerr != nil {
		return "", 0, 0, false
	}
	return fields[0], ppid, pgrp, true
}
