// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package schedule

import osexec "os/exec"

// Without process groups the command alone is killed. The agent installs only
// on macOS and Linux.
func ownGroup(*osexec.Cmd) {}

func killGroup(int) {}
