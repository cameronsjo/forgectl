//go:build unix

package cli

// hubDeskWaiting counts the desk's waiting items through attention's
// read-only desk open. ok is false when there is no desk or it cannot be read.
func hubDeskWaiting() (waiting int, ok bool) {
	items, state := attentionDesk()
	return len(items), state == sourceOK
}

// hubAsksOpen counts the desk's open asks through attention's read-only read
// of the asks log. ok is false when there is no log, it cannot be read, or the
// asks live on another host.
func hubAsksOpen() (open int, ok bool) {
	items, _, state, _ := attentionAsks(attentionNow().UTC())
	return len(items), state == sourceOK
}
