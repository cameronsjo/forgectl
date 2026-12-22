package pr

import (
	"context"
	"errors"
)

// ReviewHost is where reviews run: the one seam between this package and the
// program that holds a review's terminal. New reviews run on the host
// WithReviewHost supplies, which is herdr-core; it is an option because it is
// built in internal/cli, which this package cannot import. tmux (host_tmux.go)
// is the other implementation, kept to find and end reviews an older forgectl
// started.
//
// THE RULE every method keeps: "gone" is a positive answer. A host that could
// not read its reviews returns an error that is not ErrReviewGone, or a row in
// StateUnknown, and this package then removes nothing. The caller's ctx carries
// the time limit for work done under the lifecycle lock (tmuxbudget.go), so a
// method must stop when ctx is done.
type ReviewHost interface {
	// Check reports why this host cannot start a review, or nil. It runs
	// before anything is cloned or recorded, and creates nothing.
	Check(ctx context.Context) error

	// Target says which host process a Start would go to, as the identity to
	// record BEFORE Start is called. A crash between Start and the final record
	// write then leaves a record Find can settle. "" means the host needs none.
	Target(ctx context.Context) (string, error)

	// Start runs spec's command as a new review and returns it. A failure that
	// proves nothing was started wraps ErrReviewNotStarted; after any other
	// failure the review may be running, and its files are kept.
	Start(ctx context.Context, spec ReviewSpec) (HostedReview, error)

	// OpenShell opens an interactive shell in dir, named name. The shell is
	// not a review.
	OpenShell(ctx context.Context, name, dir string) error

	// List returns one row per review this host holds, and may add shells. A
	// review with no row is gone, so any doubt about the listing as a whole is
	// an error, and doubt about one review is a StateUnknown row for it.
	// known names reviews the caller holds records of: a host that cannot rule
	// one out, because its record is from a host process this one cannot see,
	// adds a StateUnknown row for it. List never starts the host.
	List(ctx context.Context, known []ReviewKey) ([]HostedReview, error)

	// Find returns the one review key names, for Focus or End. No match is
	// ErrReviewGone and two matches are ErrReviewAmbiguous. A finished review
	// and a new one for the same PR share a name, so a host that stores
	// identities returns the one key.ID names.
	Find(ctx context.Context, key ReviewKey) (HostedReview, error)

	// Focus shows the operator a review Find returned.
	Focus(ctx context.Context, review HostedReview) error

	// End closes a review Find returned, live or finished. ErrReviewGone means
	// it was already closed.
	End(ctx context.Context, review HostedReview) error
}

// ReviewKey names a review to a host.
type ReviewKey struct {
	// Name is the full name this package derives for the review
	// (ReviewWindowName). It is what identifies the review; a host whose own
	// names are shorter keeps the full one elsewhere and still answers with it.
	Name string
	// ID is the identity in the review's record, or "" when the record holds
	// none. One that is there and cannot be read is still passed on: the host
	// must answer "could not tell" for it, never treat it as "".
	ID string
}

// ReviewSpec is a review to start.
type ReviewSpec struct {
	Name string
	// Target is what Target returned and the record now holds. A host that
	// returned one starts the review there or not at all.
	Target  string
	Dir     string
	Command []string
	// Env and Unset are changes to an environment, not a whole one: the
	// command runs with every Env entry (KEY=VALUE) set and every Unset name
	// absent, over the environment the host supplies. tmux supplies its
	// server's. A host that must be handed a complete environment applies the
	// two to a base of its own. Unset wins when a name is in both.
	Env   []string
	Unset []string
	// Keep names variables of the operator's that the command needs, for a host
	// that builds the environment from the operator's own and would drop them.
	// Env and Unset both win over it. tmux ignores it.
	Keep []string
}

// HostedReview is one review as its host sees it.
type HostedReview struct {
	// ID is the host's durable identity for this review, the value a record
	// stores. This package stores and compares it and never reads inside it.
	ID string
	// Name is ReviewKey.Name for this review.
	Name  string
	State ReviewState
	// Label is a short form of ID for messages, "@7" under tmux.
	Label string
	// Handle is whatever the host needs back in Focus and End. Only the host
	// reads it. A List row may leave it nil.
	Handle any
}

// ReviewState is what a host knows about one review.
type ReviewState uint8

const (
	// StateUnknown means the host could not tell. It is the zero value, so a
	// state nobody set never reads as permission to remove something.
	StateUnknown ReviewState = iota
	// StateLive means the review is running.
	StateLive
	// StateFinished means the command has exited and the host still holds its
	// terminal. It takes no review slot, and it is not gone: ending it is what
	// removes the terminal. tmux never reports it, because a tmux window
	// closes with its command.
	StateFinished
	// StateGone means the host answered and holds no such review.
	StateGone
)

var (
	// ErrReviewGone is a host's clean answer that a review does not exist.
	ErrReviewGone = errors.New("the review is gone from its host")
	// ErrReviewAmbiguous means more than one review carries the name.
	ErrReviewAmbiguous = errors.New("more than one review carries that name")
	// ErrReviewHostExited means the host process is gone and left its socket
	// behind. For a count that is no reviews. It is never proof that one
	// particular review is gone.
	ErrReviewHostExited = errors.New("the review host has exited")
	// ErrReviewNotStarted means Start failed before anything could be running.
	ErrReviewNotStarted = errors.New("the review was not started")

	// errReviewMayBeRunning marks a Start that failed without proving it
	// started nothing.
	errReviewMayBeRunning = errors.New("the review may have been started")

	// errReviewStateUnknown is the error form of StateUnknown.
	errReviewStateUnknown = errors.New("the review host could not say whether the review still exists")
)

// hostError files a host's own error under one of the verdicts above. Its text
// is the host's text alone, and both stay reachable through errors.Is.
type hostError struct {
	verdict error
	cause   error
}

func (e *hostError) Error() string   { return e.cause.Error() }
func (e *hostError) Unwrap() []error { return []error{e.verdict, e.cause} }
