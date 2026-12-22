// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package restore

import "os"

// ownedByMe cannot read an owner off unix; restore needs hc, which is unix-only.
func ownedByMe(os.FileInfo) bool { return false }
