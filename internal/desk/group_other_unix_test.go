//go:build unix && !linux

package desk

import (
	"errors"

	"golang.org/x/sys/unix"
)

// endGroupMain is Linux-only: no PR_SET_CHILD_SUBREAPER elsewhere.
func endGroupMain(bool) int { return 2 }

// batchReapMain is Linux-only, for the same reason.
func batchReapMain(string) int { return 2 }

// groupHasLiveMember reports whether process group pgid still exists. With no
// /proc to tell a zombie from a live member, an unreaped zombie counts as a
// member; outside a container its new parent (launchd, init) reaps it
// promptly, and the caller's poll covers the delay.
func groupHasLiveMember(pgid int) bool {
	return !errors.Is(unix.Kill(-pgid, 0), unix.ESRCH)
}
