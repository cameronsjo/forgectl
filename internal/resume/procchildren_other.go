// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !darwin

package resume

import (
	"os"
	"strconv"
)

// readChildPids lists the processes whose parent is pid. Off Linux there is no
// /proc and the error makes the caller leave the pane open.
func readChildPids(pid int) ([]int, error) {
	// A pid /proc cannot show means its children cannot be ruled out either.
	if _, err := parentPid(pid); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range entries {
		child, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		// One that exits during the walk has no parent left to read.
		if ppid, err := parentPid(child); err == nil && ppid == pid {
			out = append(out, child)
		}
	}
	return out, nil
}
