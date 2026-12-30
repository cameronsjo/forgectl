package hcadapter

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// workerCoreTTL bounds how long a ForWorker adapter reuses a positive core
// check and `hc server status` reply across back-to-back steps of one verb
// (such as `surface brief`'s prompt check, Escape, re-check and send, or
// `surface list`'s row probes), while staying well under `surface ready` and
// `surface wait`'s poll interval so a core restart is still observed on the
// next poll.
const workerCoreTTL = 500 * time.Millisecond

// workerCache shares ForWorker's core checks and `hc server status` reads
// across one adapter and the ForWorker copies taken from it, and optionally
// shares one `hc ls --all --json` prefilter across a `surface list` call.
//
// Only positive checks are kept past the in-flight call: a canceled context or
// a core that has not come up yet is re-checked on the next call, while
// concurrent goroutines probing rows at the same moment coalesce onto one
// in-flight check.
type workerCache struct {
	mu   sync.Mutex
	core map[coreGuard]*coreEntry

	readyFlight *readyCall
	readyID     backend.ServerID
	readyUntil  time.Time

	prefilter  bool
	listFlight *listCall
	listDone   bool
	listed     map[string]bool
	listedOK   bool
}

type coreEntry struct {
	flight  *coreCall
	okUntil time.Time
}

type coreCall struct {
	done chan struct{}
	err  error
}

type readyCall struct {
	done  chan struct{}
	id    backend.ServerID
	cause *backend.StartCause
}

type listCall struct {
	done   chan struct{}
	listed map[string]bool
	ok     bool
}

func newWorkerCache() *workerCache {
	return &workerCache{core: map[coreGuard]*coreEntry{}}
}

// EnableListPrefilter makes this adapter, and every copy ForWorker takes of it,
// run one `hc ls --all --json` after core identity is verified and treat any
// local terminal address absent from that complete listing as gone without
// spawning `hc get`.
//
// The listing only ever shortens the path to gone. Each address it holds
// (including finished terminals, since `--all` retains them) is still read with
// `hc get` for its exit code and held to locate's address, creation time and
// ownership checks; a listing that fails, is truncated, or does not parse is
// ignored so every row falls back to `hc get`.
func (a *Adapter) EnableListPrefilter() {
	if a.cache == nil {
		a.cache = newWorkerCache()
	}
	a.cache.mu.Lock()
	a.cache.prefilter = true
	a.cache.mu.Unlock()
}

// cachedCheckCore is checkCore memoized per (socket, selection) for ForWorker
// adapters.
func (a *Adapter) cachedCheckCore(ctx context.Context) error {
	if a.cache == nil || a.guard == nil || ctx.Err() != nil {
		return a.checkCore(ctx)
	}
	c := a.cache
	key := *a.guard

	c.mu.Lock()
	e := c.core[key]
	if e == nil {
		e = &coreEntry{}
		c.core[key] = e
	}
	if time.Now().Before(e.okUntil) {
		c.mu.Unlock()
		return nil
	}
	if call := e.flight; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &coreCall{done: make(chan struct{})}
	e.flight = call
	c.mu.Unlock()

	err := a.checkCore(ctx)

	c.mu.Lock()
	call.err = err
	if err == nil && ctx.Err() == nil {
		e.okUntil = time.Now().Add(workerCoreTTL)
	}
	e.flight = nil
	close(call.done)
	c.mu.Unlock()
	return err
}

func (a *Adapter) prefilterEnabled() bool {
	if a.cache == nil {
		return false
	}
	a.cache.mu.Lock()
	on := a.cache.prefilter
	a.cache.mu.Unlock()
	return on
}

// cachedReadiness is readiness memoized across ForWorker calls (or a
// prefiltered list) on the same adapter selection.
func (a *Adapter) cachedReadiness(ctx context.Context) (backend.ServerID, *backend.StartCause) {
	if a.cache == nil || (a.guard == nil && !a.prefilterEnabled()) || ctx.Err() != nil {
		return a.readiness(ctx)
	}
	c := a.cache

	c.mu.Lock()
	if time.Now().Before(c.readyUntil) {
		id := c.readyID
		c.mu.Unlock()
		return id, nil
	}
	if call := c.readyFlight; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.id, call.cause
		case <-ctx.Done():
			cause := coreCause(ctx.Err())
			return backend.ServerID{}, &cause
		}
	}
	call := &readyCall{done: make(chan struct{})}
	c.readyFlight = call
	c.mu.Unlock()

	id, cause := a.readiness(ctx)

	c.mu.Lock()
	call.id, call.cause = id, cause
	if cause == nil && ctx.Err() == nil {
		c.readyID = id
		c.readyUntil = time.Now().Add(workerCoreTTL)
	}
	c.readyFlight = nil
	close(call.done)
	c.mu.Unlock()
	return id, cause
}

// invalidateReadiness drops a cached positive readiness answer after an
// unreadable `hc get`, so the next call re-verifies the core immediately.
func (a *Adapter) invalidateReadiness() {
	if a.cache == nil {
		return
	}
	a.cache.mu.Lock()
	a.cache.readyUntil = time.Time{}
	a.cache.mu.Unlock()
}

// listedAbsent reports whether the list prefilter's one `hc ls --all --json`
// proves the terminal at address is gone. False means "read it with hc get".
func (a *Adapter) listedAbsent(ctx context.Context, address string) bool {
	if a.cache == nil || ctx.Err() != nil {
		return false
	}
	c := a.cache

	c.mu.Lock()
	if !c.prefilter {
		c.mu.Unlock()
		return false
	}
	if c.listDone {
		absent := c.listedOK && !c.listed[address]
		c.mu.Unlock()
		return absent
	}
	if call := c.listFlight; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.ok && !call.listed[address]
		case <-ctx.Done():
			return false
		}
	}
	call := &listCall{done: make(chan struct{})}
	c.listFlight = call
	c.mu.Unlock()

	listed, ok := a.listAddresses(ctx)

	c.mu.Lock()
	call.listed, call.ok = listed, ok
	if ctx.Err() == nil {
		c.listed, c.listedOK, c.listDone = listed, ok, true
	}
	c.listFlight = nil
	close(call.done)
	c.mu.Unlock()
	return ok && !listed[address]
}

// listAddresses runs `hc ls --all --json` and returns the set of local
// addresses it lists. ok is false for anything short of a complete listing
// this package can read, so the caller falls back to `hc get` per row.
func (a *Adapter) listAddresses(ctx context.Context) (map[string]bool, bool) {
	res, err := a.run.RunSensitive(ctx, a.command(exec.KindHcProbe,
		exec.MustFixed("ls"),
		exec.MustFixed("--all"),
		exec.MustFixed("--json"),
	))
	if err != nil {
		return nil, false
	}
	var listing struct {
		// HiddenFinished counts finished terminals omitted from terminals[];
		// with --all it should be 0, and anything else means the listing is
		// not the whole set.
		HiddenFinished int `json:"hidden_finished"`
		Terminals      []struct {
			Address string `json:"address"`
		} `json:"terminals"`
	}
	if derr := decodeStdout(res.Stdout, &listing); derr != nil || listing.Terminals == nil || listing.HiddenFinished != 0 {
		return nil, false
	}
	set := make(map[string]bool, len(listing.Terminals))
	for _, t := range listing.Terminals {
		if t.Address == "" {
			return nil, false
		}
		if strings.Contains(t.Address, "/") {
			continue // another machine's terminal, never a local reference
		}
		set[t.Address] = true
	}
	return set, true
}
