package hcadapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/surface/backend"
)

// A `forgectl pr` review runs in an hc terminal but is not a worker: it has no
// ledger row, no worker environment and no parent. Start creates it like any
// other terminal, with the labels below added, so everything that acts on it
// afterwards (Close, locate) is the code a worker's terminal goes through.
//
// Two labels name a review. forgectl.role is a constant, because `hc ls
// --label` filters on an exact key and value, and one listing has to return
// every review. forgectl.review is which review it is.
const (
	roleLabel   = "forgectl.role"
	reviewLabel = "forgectl.review"

	roleReview      = "clean-room"
	roleReviewShell = "clean-room-shell"
)

// reviewKeyLen is the length of a review's digest, the last field of the name
// internal/pr derives for it.
const reviewKeyLen = 32

// ErrBadReviewKey reports a review key forgectl will not pass to hc.
var ErrBadReviewKey = errors.New("hc: a review key is 32 of a-z and 2-7")

// ErrCoreChanged reports a reference taken on another hc core than the one
// that answers now. It never means the terminal is gone: a core restarted
// after its core.json is deleted reports a new id while its terminals keep
// running (see Abandoned).
var ErrCoreChanged = errors.New("hc: a different herdr-core answers now than the one this was started on")

// ReviewOrigin is where a review is about to start: the core, and the
// ownership tag its terminal will carry. A caller records it before Start, so
// a crash between the two leaves a way to find the terminal.
type ReviewOrigin struct {
	Source backend.ServerSource
	Server backend.ServerID
	Tag    backend.RecoveryTag
}

// ReviewTerminal is one review's terminal.
type ReviewTerminal struct {
	// Ref is what Close takes.
	Ref backend.Ref
	// Key is the forgectl.review label, or "" when it is missing or malformed.
	Key string
	// Finished says the program has exited and hc still holds the terminal.
	Finished bool
	// Unreadable says hc lists the terminal but could not be asked about it, or
	// that its ownership label is not one forgectl writes. Ref is then not
	// usable, and nothing about any review may be concluded from its absence.
	Unreadable bool
	// Address is the terminal's hc address, for messages.
	Address string
}

// validReviewKey reports whether s is a review digest.
func validReviewKey(s string) bool {
	if len(s) != reviewKeyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// LabelReview makes Start label the terminal it creates as the review key
// names, or as a shell opened beside that review.
func (a *Adapter) LabelReview(key string, shell bool) error {
	if !validReviewKey(key) {
		return ErrBadReviewKey
	}
	role := roleReview
	if shell {
		role = roleReviewShell
	}
	a.labels = []string{roleLabel + "=" + role, reviewLabel + "=" + key}
	return nil
}

// RequireCore makes Start refuse, creating nothing, unless the core that
// answers is server.
func (a *Adapter) RequireCore(server backend.ServerID) { a.wantCore = server }

// Origin reads the core Start would use and draws the tag it would start under.
// Like every hc call it starts a core when none runs.
func (a *Adapter) Origin(ctx context.Context) (ReviewOrigin, error) {
	server, err := a.Core(ctx)
	if err != nil {
		return ReviewOrigin{}, err
	}
	tag, err := backend.NewRecoveryTag()
	if err != nil {
		return ReviewOrigin{}, err
	}
	return ReviewOrigin{Source: a.source, Server: server, Tag: tag}, nil
}

// Core reads the identity of the hc core that answers now, starting one when
// none runs.
func (a *Adapter) Core(ctx context.Context) (backend.ServerID, error) {
	server, cause := a.readiness(ctx)
	if cause != nil {
		return backend.ServerID{}, fmt.Errorf("%w: hc server status: %v", ErrUnreadable, *cause)
	}
	return server, nil
}

// reviewGetConcurrency bounds concurrent `hc get` calls inside Reviews.
const reviewGetConcurrency = 8

// Reviews lists every review terminal on the core that answers, live and
// finished, and says which core that is. Shells opened beside a review are not
// reviews and are left out. So are the terminals of connected machines, which
// `hc ls` lists too, as machine/t7: a review runs on this machine, and no
// record here names one that does not.
//
// Each listed address is read with `hc get`, so a row rests on the same record
// every other identity check in this package reads.
func (a *Adapter) Reviews(ctx context.Context) (backend.ServerID, []ReviewTerminal, error) {
	server, err := a.Core(ctx)
	if err != nil {
		return backend.ServerID{}, nil, err
	}
	res, runErr := a.run.RunSensitive(ctx, a.command(exec.KindHcReconcile,
		exec.MustFixed("ls"),
		exec.MustFixed("--all"),
		exec.MustFixed("--json"),
		exec.MustFixed("--label"),
		exec.MustFixed(roleLabel+"="+roleReview),
	))
	if runErr != nil {
		return backend.ServerID{}, nil, fmt.Errorf("%w: hc ls: %v", ErrUnreadable, classifyRunError(runErr))
	}
	var listing struct {
		Terminals []struct {
			Address string `json:"address"`
		} `json:"terminals"`
	}
	if derr := decodeStdout(res.Stdout, &listing); derr != nil || listing.Terminals == nil {
		return backend.ServerID{}, nil, fmt.Errorf("%w: hc ls returned no terminal list", ErrUnreadable)
	}
	addrs := make([]string, 0, len(listing.Terminals))
	for _, row := range listing.Terminals {
		if row.Address == "" {
			return backend.ServerID{}, nil, fmt.Errorf("%w: hc ls listed a terminal with no address", ErrUnreadable)
		}
		if strings.Contains(row.Address, "/") {
			continue
		}
		addrs = append(addrs, row.Address)
	}
	type slot struct {
		term ReviewTerminal
		keep bool
	}
	slots := make([]slot, len(addrs))
	readOne := func(i int, addr string) {
		t, state, _ := a.get(ctx, addr)
		switch {
		case state == getAbsent:
			// Removed since the listing.
		case state != getFound:
			slots[i] = slot{term: ReviewTerminal{Address: addr, Unreadable: true}, keep: true}
		default:
			slots[i] = slot{term: a.reviewTerminal(t, server), keep: true}
		}
	}
	if len(addrs) <= 1 {
		for i, addr := range addrs {
			readOne(i, addr)
		}
	} else {
		sem := make(chan struct{}, reviewGetConcurrency)
		var wg sync.WaitGroup
		for i, addr := range addrs {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				readOne(i, addr)
			})
		}
		wg.Wait()
	}
	out := make([]ReviewTerminal, 0, len(addrs))
	for _, s := range slots {
		if s.keep {
			out = append(out, s.term)
		}
	}
	return server, out, nil
}

// reviewTerminal reads a review out of a terminal record.
func (a *Adapter) reviewTerminal(t terminal, server backend.ServerID) ReviewTerminal {
	out := ReviewTerminal{Address: t.Address, Finished: t.State == stateFinished}
	if key := t.Labels[reviewLabel]; validReviewKey(key) {
		out.Key = key
	}
	tag, err := backend.ParseOwnershipName(t.Labels[ownerLabel])
	if err == nil {
		out.Ref, err = a.reference(t, tag, server)
	}
	out.Unreadable = err != nil
	return out
}

// LocateReview reads the terminal ref names by its recorded address, whatever
// its labels say now: labels can be rewritten, so an address and creation time
// that match are still the review. server is the core Reviews reported.
//
// ErrWorkerGone means hc proved it gone. ErrCoreChanged and ErrUnreadable mean
// nothing was proved.
func (a *Adapter) LocateReview(ctx context.Context, ref backend.Ref, server backend.ServerID) (ReviewTerminal, error) {
	id, err := ref.HcIdentity()
	if err != nil {
		return ReviewTerminal{}, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if !ref.Server().Matches(server) {
		return ReviewTerminal{}, ErrCoreChanged
	}
	t, state, _ := a.get(ctx, id.Terminal())
	switch state {
	case getAbsent:
		return ReviewTerminal{}, ErrWorkerGone
	case getFound:
	default:
		return ReviewTerminal{}, fmt.Errorf("%w: hc get %s failed", ErrUnreadable, id.Terminal())
	}
	switch {
	case t.CreatedMS != id.CreatedMS():
		// hc handed the address out again after `hc rm`.
		return ReviewTerminal{}, ErrWorkerGone
	case t.Labels[ownerLabel] != ref.OwnershipName():
		return ReviewTerminal{}, fmt.Errorf("%w: %s is this review's terminal, but its forgectl.surface label changed, so forgectl will not act on it; end it with hc kill %s and hc rm %s",
			ErrUnreadable, t.Address, t.Address, t.Address)
	}
	return ReviewTerminal{Ref: ref, Address: t.Address, Finished: t.State == stateFinished}, nil
}

// LabelRole is the label that marks a terminal as a review's.
const LabelRole = roleLabel
