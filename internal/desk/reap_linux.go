//go:build linux

package desk

import "golang.org/x/sys/unix"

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
