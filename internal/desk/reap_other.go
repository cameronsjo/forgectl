//go:build unix && !linux

package desk

// adoptOrphans is Linux-only (PR_SET_CHILD_SUBREAPER); elsewhere orphans go
// to the system's init, which reaps them.
func adoptOrphans() bool { return false }

func reapOrphans() {}

func reapGroupOrphans(map[int]bool, func(int) bool) {}
