// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package schedule

import (
	"errors"
	"os"
	osexec "os/exec"
	"syscall"
	"time"
)

// ownGroup starts cmd in its own process group and makes the end of its
// context send that group SIGTERM, so a job that deletes files can finish
// the one it is on.
func ownGroup(cmd *osexec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// endGroup ends what is left of a group whose leader has exited: SIGTERM, then
// SIGKILL for what is still there after grace. It reports whether anything was
// left.
func endGroup(pid int, grace time.Duration) bool {
	if syscall.Kill(-pid, syscall.SIGTERM) != nil {
		return false
	}
	for deadline := time.Now().Add(grace); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-pid, 0) != nil {
			return true
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL) // already gone is fine
	return true
}
