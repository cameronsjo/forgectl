package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/pr"
)

// reviewLedger is a pr.ReviewHost that holds its reviews in memory: Start adds
// one and List replays what is still there.
//
// A stateless double cannot express that. It answers List identically before
// and after a dispatch, so either admission sees phantom live reviews or
// verification sees an empty host and calls every healthy review gone.
//
// PrepareMany fans out, so every read and write is under the mutex.
type reviewLedger struct {
	mu     sync.Mutex
	live   []pr.HostedReview
	nextID int

	// diesOnDispatch names reviews that Start successfully and exit at once, so
	// they are gone by the time verification lists. This is forgectl#242's
	// exact failure, and the only way to reach the gone branch honestly.
	diesOnDispatch map[string]bool
	// dieAll is diesOnDispatch for every review, for callers that would
	// otherwise have to spell a derived name (a local review's, say).
	dieAll bool
	// launchFails names reviews whose Start itself errors, leaving a prepared
	// clean room behind.
	launchFails map[string]bool
	// listErr, when set, is returned once List has been called more than
	// listErrAfter times. Bulk lists at admission, again inside the reservation
	// hold, and again at verification, so listErrAfter=2 fails exactly the
	// verification sweep.
	listErr      error
	listErrAfter int
	// checkErr is what Check returns.
	checkErr error
	// hang makes List, Find and End wait for their context to end.
	hang bool
	// onCall is called with each verb as it arrives, outside the mutex.
	onCall func(verb string)

	verbs   []string
	started []pr.ReviewSpec
	shells  []string
}

var _ pr.ReviewHost = (*reviewLedger)(nil)

func newReviewLedger() *reviewLedger {
	return &reviewLedger{diesOnDispatch: map[string]bool{}, launchFails: map[string]bool{}}
}

// ledgerID is a herdr-core identity numbered n, at terminal t<n> once started.
func ledgerID(n int, pending bool) string {
	id := fmt.Sprintf("hc:hc-default-session:%s:%032x", strings.Repeat("c", 64), n)
	if pending {
		return id
	}
	return fmt.Sprintf("%s:t%d:%d", id, n, 1700000000000+n)
}

// addLive puts a running review on the host that no record names.
func (l *reviewLedger) addLive(name string) pr.HostedReview {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextID++
	r := pr.HostedReview{ID: ledgerID(l.nextID, false), Name: name, State: pr.StateLive, Label: fmt.Sprintf("t%d", l.nextID)}
	l.live = append(l.live, r)
	return r
}

func (l *reviewLedger) note(ctx context.Context, verb string) error {
	if l.onCall != nil {
		l.onCall(verb)
	}
	l.mu.Lock()
	l.verbs = append(l.verbs, verb)
	hang := l.hang && (verb == "list" || verb == "find" || verb == "end")
	l.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (l *reviewLedger) Check(ctx context.Context) error {
	if err := l.note(ctx, "check"); err != nil {
		return err
	}
	return l.checkErr
}

func (l *reviewLedger) Target(ctx context.Context) (string, error) {
	if err := l.note(ctx, "target"); err != nil {
		return "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextID++
	return ledgerID(l.nextID, true), nil
}

func (l *reviewLedger) Start(ctx context.Context, spec pr.ReviewSpec) (pr.HostedReview, error) {
	if err := l.note(ctx, "start"); err != nil {
		return pr.HostedReview{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.started = append(l.started, spec)
	if l.launchFails[spec.Name] {
		return pr.HostedReview{}, fmt.Errorf("boom: the host refused %s", spec.Name)
	}
	if _, err := pr.ParseHcReviewID(spec.Target); err != nil {
		return pr.HostedReview{}, fmt.Errorf("start %s: target: %w", spec.Name, err)
	}
	l.nextID++
	label := fmt.Sprintf("t%d", l.nextID)
	r := pr.HostedReview{ID: spec.Target + ":" + label + ":1700000000000", Name: spec.Name, State: pr.StateLive, Label: label}
	if !l.dieAll && !l.diesOnDispatch[spec.Name] {
		l.live = append(l.live, r)
	}
	return r, nil
}

func (l *reviewLedger) OpenShell(ctx context.Context, name, dir string) error {
	if err := l.note(ctx, "shell"); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.shells = append(l.shells, name+" in "+dir)
	return nil
}

func (l *reviewLedger) List(ctx context.Context, _ []pr.ReviewKey) ([]pr.HostedReview, error) {
	if err := l.note(ctx, "list"); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listErr != nil && countStrings(l.verbs, "list") > l.listErrAfter {
		return nil, l.listErr
	}
	return slices.Clone(l.live), nil
}

func (l *reviewLedger) Find(ctx context.Context, key pr.ReviewKey) (pr.HostedReview, error) {
	if err := l.note(ctx, "find"); err != nil {
		return pr.HostedReview{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listErr != nil && l.listErrAfter == 0 {
		return pr.HostedReview{}, l.listErr
	}
	var found []pr.HostedReview
	for _, r := range l.live {
		if r.Name == key.Name && (key.ID == "" || sameLedgerReview(r.ID, key.ID)) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return pr.HostedReview{}, pr.ErrReviewGone
	case 1:
		return found[0], nil
	}
	return pr.HostedReview{}, pr.ErrReviewAmbiguous
}

func (l *reviewLedger) Focus(ctx context.Context, _ pr.HostedReview) error {
	return l.note(ctx, "focus")
}

func (l *reviewLedger) End(ctx context.Context, r pr.HostedReview) error {
	if err := l.note(ctx, "end"); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.live = slices.DeleteFunc(l.live, func(o pr.HostedReview) bool { return o.ID == r.ID })
	return nil
}

// sameLedgerReview reports whether a recorded identity, pending or not, names
// the started review id does.
func sameLedgerReview(id, recorded string) bool {
	a, aerr := pr.ParseHcReviewID(id)
	b, berr := pr.ParseHcReviewID(recorded)
	return aerr == nil && berr == nil && a.Ref.Tag() == b.Ref.Tag()
}

func countStrings(ss []string, want string) int {
	n := 0
	for _, s := range ss {
		if s == want {
			n++
		}
	}
	return n
}

// calls counts the calls that arrived with verb.
func (l *reviewLedger) calls(verb string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return countStrings(l.verbs, verb)
}

// startedNames is the name of every review Start was asked for, in order.
func (l *reviewLedger) startedNames() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(l.started))
	for _, s := range l.started {
		names = append(names, s.Name)
	}
	return names
}

// client builds a pr.Client over the ledger with a zero-cost dispatch waiter,
// so the real VerifyDispatched path runs without the production eight-second
// delay. Its sessions dir is throwaway unless opts names one.
func (l *reviewLedger) client(t *testing.T, run exec.Runner, opts ...pr.Option) *pr.Client {
	t.Helper()
	return pr.New(run, append([]pr.Option{
		pr.WithReviewHost(l),
		pr.WithSessionsDir(t.TempDir()),
		pr.WithFindingsDir(t.TempDir()),
		pr.WithDispatchWait(func(context.Context) error { return nil }),
	}, opts...)...)
}

// prepareRunner fakes the gh and git calls a remote Prepare makes.
func prepareRunner() *exec.FakeRunner {
	return &exec.FakeRunner{RunFunc: func(name string, args []string) (string, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "pr" && args[1] == "view" {
			return `{"headRefName":"feature","headRefOid":"abc123",` +
				`"headRepositoryOwner":{"login":"cameronsjo"},"headRepository":{"name":"forgectl"}}`, nil
		}
		return "", nil
	}}
}

// errHostExploded stands for any host failure that proves nothing.
var errHostExploded = errors.New("boom: the review host exploded")
