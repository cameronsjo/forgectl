package workflow

import (
	"os"
	"os/signal"
	"sync"
)

// sandboxGuard removes the run's sandbox when a terminating signal arrives
// while Executor.Run is executing steps, then ends the process by that signal
// (forgectl#1710). Go's default for SIGINT, SIGTERM and SIGHUP ends the
// process with every defer unrun, so without it a Ctrl-C during a step after
// worktree or clone left the temp checkout behind, and `--resume` cannot
// reuse it.
//
// It is one more subscriber beside reportOnSignal (internal/cli), not a
// replacement: neither resets the signal. Each stops only its own channel and
// re-raises, so whichever finishes last meets the default and the process
// dies by the signal, after the status row is written and the sandbox is
// removed.
type sandboxGuard struct {
	ch   chan os.Signal
	stop func(chan<- os.Signal)
	// die ends the process by sig. It never returns in production; tests
	// inject one that records and returns.
	die func(os.Signal)

	// mu orders the handler against track and the error paths' cleanup, so
	// the sandbox is removed once, by whoever gets there first, and the
	// loser waits for it.
	mu        sync.Mutex
	workspace string
	cleaned   bool

	done   chan struct{}
	exited chan struct{}
}

// armSandboxGuard registers for guardedSignals that the process does not
// ignore, and starts the handler. A signal inherited as ignored stays
// ignored: signal.Notify on it would re-enable it, and nohup's SIGHUP must
// not become fatal for the length of a run.
func armSandboxGuard() *sandboxGuard {
	var sigs []os.Signal
	for _, s := range guardedSignals {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	// Buffered by one: signal.Notify never blocks on a send.
	ch := make(chan os.Signal, 1)
	if len(sigs) > 0 {
		signal.Notify(ch, sigs...)
	}
	return startSandboxGuard(ch, signal.Stop, dieBySignal)
}

// startSandboxGuard is the seam a unit test drives with an injected channel,
// stop and die.
func startSandboxGuard(ch chan os.Signal, stop func(chan<- os.Signal), die func(os.Signal)) *sandboxGuard {
	g := &sandboxGuard{ch: ch, stop: stop, die: die, done: make(chan struct{}), exited: make(chan struct{})}
	go g.watch()
	return g
}

func (g *sandboxGuard) watch() {
	defer close(g.exited)
	select {
	case sig := <-g.ch:
		g.fire(sig)
	case <-g.done:
	}
}

// track records the workspace the run's Context names now, "" for none.
func (g *sandboxGuard) track(workspace string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.cleaned {
		g.workspace = workspace
	}
}

// cleanup removes the tracked workspace once (cleanupSandbox). Later calls,
// and track, do nothing.
func (g *sandboxGuard) cleanup() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cleaned {
		return
	}
	g.cleaned = true
	cleanupSandbox(g.workspace)
}

func (g *sandboxGuard) fire(sig os.Signal) {
	g.cleanup()
	g.stop(g.ch)
	g.die(sig)
}

// release ends the watch when Run returns. A signal the watcher took is
// still being handled, and release waits for it: the handler owns the exit.
// A signal queued after the watcher stopped is handled here.
func (g *sandboxGuard) release() {
	close(g.done)
	<-g.exited
	g.stop(g.ch)
	select {
	case sig := <-g.ch:
		g.fire(sig)
	default:
	}
}
