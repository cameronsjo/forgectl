// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !darwin

package slot

import "runtime"

// DefaultMax is the number of CPUs this process may use.
func DefaultMax() int { return runtime.NumCPU() }
