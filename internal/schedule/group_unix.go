// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package schedule

import (
	"errors"
	"os"
	osexec "os/exec"
	"syscall"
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

func killGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) } // already gone is fine
