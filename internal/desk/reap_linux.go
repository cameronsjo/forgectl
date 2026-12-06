//go:build linux

package desk

import "golang.org/x/sys/unix"

// adoptOrphans makes this process the reaper for the script's descendants:
// when the script's shell dies, what it started is reparented here instead of
// to PID 1. A PID 1 that never reaps (a container entrypoint, a VM agent) keeps
// those orphans as zombies, which still count as members of the process group,
// so endGroup would wait out the whole grace for processes already dead.
func adoptOrphans() {
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) // without it, cleanup still ends at the grace
}

// reapOrphans collects every child that has already exited. Call it only once
// cmd.Wait has returned for the script: a wait on any child would otherwise
// take the script's own status from os/exec.
func reapOrphans() {
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		if pid <= 0 || err != nil {
			return
		}
	}
}
