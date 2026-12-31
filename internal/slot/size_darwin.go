// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build darwin

package slot

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// DefaultMax is the number of performance cores, or of all CPUs when the
// machine does not tell them apart (an Intel Mac).
func DefaultMax() int {
	if n, err := unix.SysctlUint32("hw.perflevel0.physicalcpu"); err == nil && n > 0 {
		return int(n)
	}
	return runtime.NumCPU()
}
