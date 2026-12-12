// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package restore

import (
	"os"
	"syscall"
)

func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
