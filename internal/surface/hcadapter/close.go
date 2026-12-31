package hcadapter

import (
	"context"
	"errors"
	"fmt"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// locateState is what locate established about a reference.
type locateState uint8

const (
	locateInvalid locateState = iota
	locateFound
	locateAbsent
	locateMismatch
	locateUnreadable
)

// locate finds the terminal a reference names and proves it is forgectl's.
//
// Three checks, in order, and all three must hold before anything acts:
//
//  1. The reference's source is the one this process selects, and the core's
//     id fingerprints to the reference's server. A reference taken under
//     another HC_SESSION, or before the core's state was wiped, is a
//     mismatch.
//  2. `hc get <address>` finds the terminal. not_found on a matching core is
//     proof it is gone.
//  3. The terminal carries the reference's ownership marker in its
//     forgectl.surface label and was created at the reference's time. An
//     address hc handed out again after `hc rm` fails here.
//
// An adapter from ForWorker first checks that a core listens, so none of this
// starts one.
func (a *Adapter) locate(ctx context.Context, ref backend.Ref) (terminal, locateState, backend.StartCause) {
	id, err := ref.HcIdentity()
	if err != nil {
		return terminal{}, locateUnreadable, backend.NewStartCause(backend.FailureInternal, err)
	}
	if ref.Source() != a.source {
		return terminal{}, locateMismatch, backend.NewStartCause(backend.FailureIdentityMismatch,
			errors.New("the reference names a different hc session selection"))
	}
	if err := a.cachedCheckCore(ctx); err != nil {
		return terminal{}, locateUnreadable, coreCause(err)
	}
	server, cause := a.cachedReadiness(ctx)
	if cause != nil {
		return terminal{}, locateUnreadable, *cause
	}
	if !ref.Server().Matches(server) {
		state, cause := a.otherCore(ctx)
		return terminal{}, state, cause
	}
	if a.listedAbsent(ctx, id.Terminal()) {
		return terminal{}, locateAbsent, backend.StartCause{}
	}
	t, state, gcause := a.get(ctx, id.Terminal())
	switch state {
	case getAbsent:
		return terminal{}, locateAbsent, backend.StartCause{}
	case getUnreadable:
		a.invalidateReadiness()
		c := backend.NewStartCause(backend.FailureUnavailable, errors.New("hc get failed"))
		if gcause != nil {
			c = *gcause
		}
		return terminal{}, locateUnreadable, c
	case getFound:
	}
	if !isWorker(t, ref, id) {
		return terminal{}, locateMismatch, backend.NewStartCause(backend.FailureIdentityMismatch,
			errors.New("the terminal at this address is not the one forgectl started"))
	}
	return t, locateFound, backend.StartCause{}
}

// isWorker reports whether t is the terminal ref names: the same address,
// creation time and ownership marker.
func isWorker(t terminal, ref backend.Ref, id backend.HcIdentity) bool {
	return t.Address == id.Terminal() && t.CreatedMS == id.CreatedMS() && t.Labels[ownerLabel] == ref.OwnershipName()
}

// Close kills the worker's program, when it still runs, and removes its
// terminal. A retry after a failed rm finds a finished terminal and only
// removes it, so Close is safe to repeat.
func (a *Adapter) Close(ctx context.Context, ref backend.Ref) backend.CloseResult {
	t, state, cause := a.locate(ctx, ref)
	switch state {
	case locateMismatch:
		return backend.NewCloseIdentityMismatch(cause)
	case locateUnreadable:
		return backend.NewCloseUnreadable(cause)
	case locateAbsent:
		return backend.NewCloseAlreadyGone()
	case locateFound:
	case locateInvalid:
		return backend.NewCloseUnreadable(backend.NewStartCause(backend.FailureInternal,
			errors.New("the terminal lookup produced no usable state")))
	}
	// debt: two windows stay open. locate's `hc get` is the last call before
	// kill, and recheckBeforeRemove's is the last before rm, but kill and rm
	// each act on the address in the next hc call, so an `hc rm` plus address
	// reuse in either gap would still hit another terminal. The re-checks
	// narrow the windows to one hc round trip each (the finished-terminal path
	// has the get-to-rm one only); hc 0.1.15 has no expected-identity guard
	// on kill, rm or send, and the 0.1.21 help offers none either (not
	// exercised). Close them when hc adds one (cameronsjo/forgectl#1579).
	if t.State == stateLive {
		res, err := a.run.RunSensitive(ctx, a.command(exec.KindHcCleanup,
			exec.MustFixed("kill"),
			exec.MustFixed("--json"),
			exec.EndOfOptions(),
			exec.Opaque(t.Address),
		))
		if err != nil {
			if errorKind(res.Stderr) == kindNotFound {
				return backend.NewCloseAlreadyGone()
			}
			return backend.NewCloseFailed(classifyRunError(err))
		}
		// kill can take a while, and the killed terminal is a finished one
		// that anything may remove. Check again right before rm, so an
		// address hc handed out meanwhile is left alone.
		if done, res := a.recheckBeforeRemove(ctx, ref, t); done {
			return res
		}
	}
	res, err := a.run.RunSensitive(ctx, a.command(exec.KindHcCleanup,
		exec.MustFixed("rm"),
		exec.MustFixed("--json"),
		exec.EndOfOptions(),
		exec.Opaque(t.Address),
	))
	if err != nil {
		switch errorKind(res.Stderr) {
		case kindNotFound:
			return backend.NewCloseClosed()
		case kindLive:
			// kill returned before the program finished exiting. A retry
			// finds it finished and only removes it.
			return backend.NewCloseFailed(backend.NewStartCause(backend.FailureTargetBusy,
				errors.New("the worker's program is still stopping; run close again")))
		}
		return backend.NewCloseFailed(classifyRunError(err))
	}
	return backend.NewCloseClosed()
}

// recheckBeforeRemove reads the terminal again after kill. was is the
// terminal locate proved to be the worker's. done is true when Close must
// stop with res:
//   - the address is empty, or holds a terminal with another creation time:
//     hc handed the address out again after `hc rm`, so the worker's own
//     terminal is gone and close reports it closed without touching the
//     newcomer;
//   - the same terminal (address and creation time) now carries another
//     forgectl.surface label: it is still the worker whatever the label says
//     (see Abandoned), so rm is skipped and close fails, keeping the ledger
//     row;
//   - hc could not be read.
//
// The core is not read again: a different core cannot hold this terminal's
// address and creation time, and the gap since locate read it is one kill.
func (a *Adapter) recheckBeforeRemove(ctx context.Context, ref backend.Ref, was terminal) (bool, backend.CloseResult) {
	t, state, cause := a.get(ctx, was.Address)
	switch state {
	case getAbsent:
		return true, backend.NewCloseClosed()
	case getUnreadable:
		c := backend.NewStartCause(backend.FailureUnavailable, errors.New("hc get failed after kill"))
		if cause != nil {
			c = *cause
		}
		return true, backend.NewCloseFailed(c)
	case getFound:
	}
	if t.Address != was.Address || t.CreatedMS != was.CreatedMS {
		return true, backend.NewCloseClosed()
	}
	if t.Labels[ownerLabel] != ref.OwnershipName() {
		return true, backend.NewCloseFailed(backend.NewStartCause(backend.FailureIdentityMismatch,
			fmt.Errorf("the terminal was sent hc kill, but its forgectl.surface label changed, so it was not removed; remove it with hc rm %s, then run surface close again", t.Address)))
	}
	return false, backend.CloseResult{}
}

// Probe reports whether the worker still runs. A finished terminal is gone:
// its program has exited, and close only removes the record. One whose program
// ended cleanly (exit 0 or 130, no signal) is a finished probe, which is still
// gone but carries the exit code; every other ending reads as plain gone.
func (a *Adapter) Probe(ctx context.Context, ref backend.Ref) backend.ProbeResult {
	t, state, cause := a.locate(ctx, ref)
	switch state {
	case locateMismatch:
		return backend.NewProbeIdentityMismatch(cause)
	case locateUnreadable:
		return backend.NewProbeUnreadable(cause)
	case locateAbsent:
		return backend.NewProbeGone()
	case locateFound:
		if t.State == stateFinished {
			if code, ok := t.CleanExit(); ok {
				return backend.NewProbeFinished(code)
			}
			return backend.NewProbeGone()
		}
		return backend.NewProbePresent()
	case locateInvalid:
	}
	return backend.NewProbeUnreadable(backend.NewStartCause(backend.FailureInternal,
		errors.New("the terminal lookup produced no usable state")))
}
