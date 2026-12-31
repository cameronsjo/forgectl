//go:build !unix

package cli

// The desk is Unix only, so its counts are never available here.

func hubDeskWaiting() (int, bool) { return 0, false }

func hubAsksOpen() (int, bool) { return 0, false }
