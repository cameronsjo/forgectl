//go:build unix

package workflow

import (
	"os"
	"syscall"
	"time"
)

// guardedSignals are the terminating signals a run removes its sandbox on:
// SIGINT (Ctrl-C), SIGTERM, and SIGHUP (a closed terminal or a dropped SSH
// session).
var guardedSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// dieBySignal re-raises sig so the process dies by it, as it did before the
// guard: a shell loop reads death by SIGINT as stop, and exit 130 as a child
// that handled it. The caller has already stopped its own channel; it does
// not reset the signal, so another subscriber (reportOnSignal) still gets it
// and re-raises in turn. The 128+N exit is the fallback when the re-raise has
// not taken within a second.
func dieBySignal(sig os.Signal) {
	s, ok := sig.(syscall.Signal)
	if !ok {
		os.Exit(1)
	}
	_ = syscall.Kill(syscall.Getpid(), s)
	time.Sleep(time.Second)
	os.Exit(128 + int(s))
}
