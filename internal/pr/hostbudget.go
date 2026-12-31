package pr

import (
	"context"
	"time"
)

// lockedHostBudget bounds the host work a lifecycle-lock holder does, so a hung
// host cannot hold the lock until the operator kills the process
// (forgectl#556, forgectl#656). Every host call made under the lock goes
// through a hostBudget; the sites are listed in the lock contract on
// withLifecycleLock (lifecycle_unix.go).
//
// 3 s: a healthy host answers each call in single-digit milliseconds, so this
// is three orders of magnitude of headroom for a loaded machine, while staying
// well under defaultLockWait (10 s) — a verb queued behind a hung holder still
// acquires the lock once the budget lapses, instead of timing out with it.
//
// The deadline only bounds the host CLIENT process's lifetime if the runner
// also stops waiting on pipes a grandchild inherited: exec's pipeWaitDelay adds
// up to 500 ms on top for that. It is a var only so a test can shrink it.
var lockedHostBudget = 3 * time.Second

// budgetTimeout derives one bounded unit's context. Production is exactly
// context.WithTimeout on the wall clock. It is a var only so a test can drive
// the deadline from a test clock, which makes "slow, but inside the bound"
// exact instead of a race against a loaded machine (forgectl#757). Tests
// overriding it must restore it and must not run in parallel.
var budgetTimeout = context.WithTimeout

// hostBudget hands every bounded unit of host work — one teardown's
// resolve-and-kill, one liveness or occupancy read — its OWN full
// lockedHostBudget deadline, and remembers whether any of them was cut off.
// It detects an UNRESPONSIVE host; it does not cap total time. A slow but
// healthy host therefore never runs a sweep down: every unit that answers
// inside the bound leaves the next one a full bound of its own.
//
// A single call site takes a fresh one through boundedHost. A sweep that makes
// host calls in a loop under one lock hold (Cleanup) shares ONE across the
// loop so that, once a call has actually timed out, it stops asking for
// the rest of the sweep. The lock hold is then at most the cost of the
// sessions before the first timeout plus that one timeout, rather than one
// timeout per session.
//
// Not safe for concurrent use; every holder is a single goroutine under the
// lifecycle lock.
type hostBudget struct {
	// limit is the bound each unit gets: lockedHostBudget, unless the client
	// was built with WithLockedHostBudget.
	limit time.Duration
	// cutOff is set once any bounded call ended with its context done — the
	// deadline passed, or the caller cancelled. Either way the host did not answer
	// in time, and a sweep stops asking it.
	cutOff bool
}

func (c *Client) newHostBudget() *hostBudget {
	return &hostBudget{limit: c.hostBudgetLimit()}
}

// hostBudgetLimit is this client's bound on one unit of host work under the
// lifecycle lock: the package default, or WithLockedHostBudget's override.
// The default is read at each call, so an in-package test that swaps the
// variable still governs every client.
func (c *Client) hostBudgetLimit() time.Duration {
	if c.hostBudget > 0 {
		return c.hostBudget
	}
	return lockedHostBudget
}

// bound returns ctx limited to one full budget limit. The returned done
// func must be called once the host work is over: it records whether the
// deadline (or the caller) cut the work off, and releases the context.
func (b *hostBudget) bound(ctx context.Context) (context.Context, func()) {
	bctx, cancel := budgetTimeout(ctx, b.limit)
	return bctx, func() {
		if bctx.Err() != nil {
			b.cutOff = true
		}
		cancel()
	}
}

// exhausted reports whether a caller should stop asking the host at all: an
// earlier call under this budget was already cut off.
func (b *hostBudget) exhausted() bool { return b.cutOff }

// boundedHost bounds one call site's host work with a fresh budget.
func (c *Client) boundedHost(ctx context.Context) (context.Context, func()) {
	return c.newHostBudget().bound(ctx)
}
