package pr

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/launch"
	"github.com/cameronsjo/forgectl/internal/sandbox"
	"github.com/cameronsjo/forgectl/internal/theme"
	"github.com/cameronsjo/forgectl/internal/tmux"
)

// defaultTmuxSession is the tmux session the review windows live under. A
// window is targeted as "<session>:pr-<owner>-<N>". Overridable for tests via
// WithTmuxSession.
const defaultTmuxSession = "forgectl"

// Client is the ops-layer entry point for `forgectl pr`. It drives gh and git
// through the exec.Runner seam, runs reviews on a ReviewHost, and gates every
// review-post behind an injectable human approval function.
type Client struct {
	run exec.Runner

	// host is where new reviews start (host.go), WithReviewHost's. older is
	// tmux, which holds the reviews an older forgectl started; it is asked only
	// about records that say so (hostFor). terminalHost is what a new record
	// says (Breadcrumb.TerminalHost).
	//
	// Without WithReviewHost the two are the same tmux host. No shipped command
	// builds a client that way (internal/cli's newPrClient is the only builder,
	// and a test holds it to that); this package's tests do.
	host         ReviewHost
	older        ReviewHost
	terminalHost string
	tmuxClient   *tmux.Client

	// githubHost is the configured [github] host: what an empty Ref.Host
	// means, and the host the @me searches (which name no repository) run
	// on. pin returns a runner whose gh subprocesses are pinned to a given
	// host — internal/cli passes githubauth.Runner, which this package
	// cannot import (githubauth imports it). Every gh call about a PR runs
	// on pin(host) AND names that host in --repo, so the pin and the
	// argument can never disagree (#413). Defaults: defaultGitHubHost and
	// an identity pin, which only tests rely on.
	githubHost string
	pin        func(host string) exec.Runner

	// sessionsDir is the forgectl-owned breadcrumb directory
	// (config.PrSessionsDir); the breadcrumb location check enforces that a
	// loaded path resolves to inside it. Injectable for tests.
	sessionsDir string

	// fs is the record writer's filesystem seam (record.go). Production is the
	// real filesystem; tests inject a fault-and-log double.
	fs recordFS

	// lockWait bounds withLifecycleLock's wait for the cross-process lifecycle
	// lock (lifecycle_unix.go). Zero means the default; tests shorten it.
	//
	// The lifecycle lock replaced the former in-process sessionsMu: every site
	// that serialized record reads and writes now serializes them across
	// processes too. It is still NOT protection against a hostile same-uid
	// writer — see the residual note on discardStale.
	lockWait time.Duration

	// tmuxBudget, when positive, replaces lockedTmuxBudget as the bound on
	// each unit of tmux work done under the lifecycle lock (tmuxbudget.go).
	// Zero means the default. It exists for integration tests that run the
	// REAL tmux on a loaded machine, where one fork and exec can take longer
	// than the production bound and the test would then assert on the budget
	// instead of on the behavior it is about (forgectl#1120).
	tmuxBudget time.Duration

	// onLock, when non-nil, is called with ("acquire"|"release") around every
	// successful lifecycle-lock hold. It exists so an in-package test can prove
	// a composite verb takes ONE hold and does no long work inside it — the
	// ordering property the crash-safety design rests on, which is otherwise
	// invisible from outside. Never set in production.
	onLock func(verb, event string)

	// afterLockOpen, when non-nil, is called once withLifecycleLock has
	// opened and Fstat'ed the lock file and before it first tries the flock.
	// It lets an in-package test swap the lock's path after the checked open,
	// deterministically, to prove the timeout diagnostic reads the descriptor
	// rather than the path (forgectl#621). Never set in production.
	afterLockOpen func()

	// findingsDir is the forgectl-owned directory (config.PrFindingsDir) that
	// holds `forgectl pr local` findings — the deliverable of a local
	// clean-room review, which must outlive the disposable workspace.
	// Injectable for tests.
	findingsDir string

	// tmuxSession is the session under which review windows are created.
	tmuxSession string

	// approve is the human approval gate. It receives the drafted review and
	// returns whether a post is authorized. No review-post argv reaches the
	// Runner unless approve returns true. Defaults to a huh confirm; tests
	// inject a deterministic decision.
	approve func(review string) (bool, error)

	// confirmRemoval is the gate on a DESTRUCTIVE repair. It is a separate seam
	// from approve on purpose: approve authorizes posting a review, and its huh
	// form asks "Post this review to the PR?" — a question whose yes must never
	// have meant "delete this clean room". Sharing one field also meant a caller
	// wiring an auto-approver for posting silently auto-approved deletions.
	// Defaults to a huh confirm naming the removal; tests inject a decision.
	confirmRemoval func(prompt string) (bool, error)

	// approvalTheme styles the default gate's huh form. It is a separate field
	// rather than a captured value because New installs the default approver
	// before options run, so a theme supplied by an option would arrive too
	// late to be closed over. Zero value is Artificer dark, which is what the
	// gate rendered before it was themed at all.
	approvalTheme theme.Theme

	// isTTY reports whether an interactive gate can be shown. When false (or
	// --headless), the post path stages only and never auto-posts.
	isTTY func() bool

	// dispatchWait is the one post-dispatch observation delay. Tests inject a
	// zero-cost waiter; production waits long enough to observe delayed harness
	// startup failures without sleeping once per review.
	dispatchWait func(context.Context) error

	// sandboxSupported reports whether Claude Code's sandbox can run on this
	// host; launchInline refuses to dispatch the Claude reviewer when it
	// cannot (claudeSandboxSupported, forgectl#694). Tests inject a decision.
	sandboxSupported func() error

	// windowEnv resolves the environment forgectl adds to a review window, as
	// `KEY=VALUE` entries. It is a FUNCTION rather than a slice for two
	// reasons, both load-bearing:
	//
	//   - Import direction. The one composer every launch path shares lives in
	//     internal/cli, which internal/pr cannot import. A closure carries it
	//     in without a shared-types package.
	//   - Refusal timing. Composing can fail (an unresolvable [proxy]
	//     launch_profile), and that refusal belongs to the verbs that START a
	//     harness. Resolving at construction would make `pr list` and
	//     `pr teardown` fail on a config neither one reads.
	//
	// nil means the review gets only what its host supplies (ReviewSpec.Env). A
	// review on a proxy-only network fails at its first request under that
	// default, which is what this field exists to fix.
	windowEnv func() ([]string, error)
}

// resolveWindowEnv is the single reader of windowEnv, so the nil default and
// the refusal are handled once rather than at each dispatch site.
func (c *Client) resolveWindowEnv() ([]string, error) {
	if c.windowEnv == nil {
		return nil, nil
	}
	return c.windowEnv()
}

// Option configures a Client at construction.
type Option func(*Client)

// WithSessionsDir overrides the breadcrumb directory (default:
// config.PrSessionsDir()) — used in tests to point at a temp dir.
func WithSessionsDir(dir string) Option {
	return func(c *Client) { c.sessionsDir = dir }
}

// WithFindingsDir overrides the local-review findings directory (default:
// config.PrFindingsDir()) — used in tests to point at a temp dir.
func WithFindingsDir(dir string) Option {
	return func(c *Client) { c.findingsDir = dir }
}

// WithWindowEnv supplies the resolver for the environment every review window
// is created with — see Client.windowEnv for why it is a function.
//
// This package does not inspect values; the production resolver
// (internal/cli's injectedWindowEnv) refuses a URL carrying user:pass@ before
// it gets here. herdr-core never sees the entries at all: they reach the
// reviewer over a private socket, not on a command line.
func WithWindowEnv(resolve func() ([]string, error)) Option {
	return func(c *Client) { c.windowEnv = resolve }
}

// WithGitHubHost supplies the configured [github] host and the host-pinning
// runner factory (see Client.githubHost). host is validated where it is used,
// so an invalid configured value fails each PR call categorically rather than
// failing construction for verbs that never reach gh.
func WithGitHubHost(host string, pin func(host string) exec.Runner) Option {
	return func(c *Client) { c.githubHost, c.pin = host, pin }
}

// GitHubHost is the configured [github] host: what an empty Ref.Host means,
// and the default host the reviewed store reads legacy marks as.
func (c *Client) GitHubHost() string { return c.githubHost }

// recordHost is the host a new record for ref persists: empty for a local
// session, which has no forge, and otherwise the concrete host its gh calls
// use — so the record keeps meaning that host if [github] host later changes.
// An invalid host is left empty here; the gh call that needs it refuses.
func (c *Client) recordHost(ref Ref) string {
	if ref.IsLocal() {
		return ""
	}
	host, _, err := c.prHost(ref)
	if err != nil {
		return ""
	}
	return host
}

// prHost returns the host a PR-scoped gh call for ref must use, and a runner
// pinned to it. An empty Ref.Host means the configured host. The value is
// re-validated here, at the last point before it becomes argv and GH_HOST,
// whatever path produced it.
func (c *Client) prHost(ref Ref) (string, exec.Runner, error) {
	host := ref.Host
	if host == "" {
		host = c.githubHost
	}
	if !ValidHostSegment(host) {
		return "", nil, errors.New("the PR's GitHub host failed validation; check [github] host in config.toml")
	}
	return host, c.pin(host), nil
}

// WithTmuxSession overrides the tmux session review windows are created under.
//
// The name is stored as tmux stores it (tmux.StoredSessionName): tmux lists a
// session created as "x.y" as "x_y", and every comparison below is against a
// listed name, so a raw "x.y" would never match its own session's windows
// (forgectl#815).
func WithTmuxSession(name string) Option {
	return func(c *Client) { c.tmuxSession = tmux.StoredSessionName(name) }
}

// WithReviewHost supplies the herdr-core host new reviews start on. The tmux
// options then only configure how reviews an older forgectl started are found.
func WithReviewHost(host ReviewHost) Option {
	return func(c *Client) { c.host = host }
}

// WithTmuxClient supplies the tmux boundary the default host uses. It is
// primarily the injection point for a socket-pinned client; nil leaves the
// runner-backed environmental client in place.
func WithTmuxClient(client *tmux.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.tmuxClient = client
		}
	}
}

// WithApprover overrides the human approval gate — used in tests to supply a
// deterministic approve/deny without a TTY.
func WithApprover(fn func(review string) (bool, error)) Option {
	return func(c *Client) { c.approve = fn }
}

// WithRemovalConfirmer overrides the destructive-repair confirmation gate —
// used in tests to drive the interactive path without a TTY.
//
// Deliberately NOT the same option as WithApprover: a caller that wants
// unattended review posting must not thereby consent to unattended deletion of
// a clean room, so the two decisions are wired separately or not at all.
func WithRemovalConfirmer(fn func(prompt string) (bool, error)) Option {
	return func(c *Client) { c.confirmRemoval = fn }
}

// WithApprovalTheme supplies the resolved theme the default approval gate
// renders with, so `[theme]` preset, mode, and colour overrides reach the one
// form that decides whether a review gets posted. It styles the gate; it never
// changes what the gate decides.
//
// A no-op when WithApprover replaced the gate — an injected approver owns its
// own presentation, and silently restyling someone else's function would be
// the wrong kind of helpful.
func WithApprovalTheme(th theme.Theme) Option {
	return func(c *Client) { c.approvalTheme = th }
}

// WithTTYCheck overrides the interactive-TTY detection — used in tests.
func WithTTYCheck(fn func() bool) Option {
	return func(c *Client) { c.isTTY = fn }
}

// WithDispatchWait overrides the post-dispatch observation delay.
func WithDispatchWait(fn func(context.Context) error) Option {
	return func(c *Client) { c.dispatchWait = fn }
}

// WithRecordFS injects the record writer's filesystem seam — used in tests to
// fail one named step of the atomic write and to log the call order.
func WithRecordFS(rfs recordFS) Option {
	return func(c *Client) {
		if rfs != nil {
			c.fs = rfs
		}
	}
}

// WithLockWait overrides how long withLifecycleLock waits for the lifecycle
// lock before refusing — used in tests to make contention observable in
// milliseconds.
func WithLockWait(d time.Duration) Option {
	return func(c *Client) { c.lockWait = d }
}

// WithLockedTmuxBudget overrides how long each unit of tmux work under the
// lifecycle lock may take before it counts as unanswered — used by tests that
// drive a real tmux, so a slow fork on a loaded machine is not read as a hung
// server. Zero or less keeps the default. The default stays under the lock
// wait so a verb queued behind a holder whose tmux hung still gets the lock;
// a client that raises this past its lock wait gives that up, so raise
// WithLockWait with it if a test runs verbs concurrently.
func WithLockedTmuxBudget(d time.Duration) Option {
	return func(c *Client) { c.tmuxBudget = d }
}

// New builds a Client over the given Runner.
func New(run exec.Runner, opts ...Option) *Client {
	c := &Client{
		run:              run,
		githubHost:       defaultGitHubHost,
		pin:              func(string) exec.Runner { return run },
		tmuxClient:       tmux.New(run),
		tmuxSession:      defaultTmuxSession,
		fs:               osRecordFS{},
		isTTY:            launch.IsInteractiveTTY,
		sandboxSupported: claudeSandboxSupported,
		dispatchWait: func(ctx context.Context) error {
			timer := time.NewTimer(8 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
	if dir, err := config.PrSessionsDir(); err == nil {
		c.sessionsDir = dir
	}
	if dir, err := config.PrFindingsDir(); err == nil {
		c.findingsDir = dir
	}
	for _, opt := range opts {
		opt(c)
	}
	// Built after options, which may have replaced either half of it.
	c.older = &tmuxHost{client: c.tmuxClient, session: c.tmuxSession}
	if c.host == nil {
		c.host = c.older
	} else {
		c.terminalHost = terminalHostHc
	}
	// The default gate is installed after options so it can read the theme one
	// of them may have supplied. WithApprover still wins: an approver it set is
	// non-nil here and is left alone.
	if c.approve == nil {
		c.approve = func(review string) (bool, error) { return confirmReview(review, c.approvalTheme) }
	}
	if c.confirmRemoval == nil {
		c.confirmRemoval = func(prompt string) (bool, error) { return confirmRemoval(prompt, c.approvalTheme) }
	}
	return c
}

// hostFor is the host that holds the review a record describes.
func (c *Client) hostFor(terminalHost string) ReviewHost {
	switch {
	case terminalHost == "":
		return c.older
	case terminalHost == c.terminalHost:
		return c.host
	default:
		return blindHost{}
	}
}

// blindHost answers for a record whose host this client was not given: it can
// tell nothing, so nothing is removed.
type blindHost struct{ ReviewHost }

func (blindHost) List(_ context.Context, known []ReviewKey) ([]HostedReview, error) {
	return unknownRows(known), nil
}

func (blindHost) Find(context.Context, ReviewKey) (HostedReview, error) {
	return HostedReview{}, errReviewStateUnknown
}

// unknownRows says "could not tell" about every key.
func unknownRows(known []ReviewKey) []HostedReview {
	rows := make([]HostedReview, 0, len(known))
	for _, key := range known {
		rows = append(rows, HostedReview{ID: key.ID, Name: key.Name, State: StateUnknown})
	}
	return rows
}

// SessionsDir returns the resolved breadcrumb directory.
func (c *Client) SessionsDir() string { return c.sessionsDir }

// FindingsDir returns the resolved local-review findings directory.
func (c *Client) FindingsDir() string { return c.findingsDir }

// sandboxPrefix is the os.MkdirTemp prefix sandbox uses for every workspace
// ("forgectl-workflow-*"); the breadcrumb content check requires a workspace
// to carry this exact prefix. Narrower than a bare "forgectl-" so it can't
// match unrelated forgectl-owned temp dirs, e.g. "forgectl-findings-*"
// (findings.go) — though that one lives under config.PrFindingsDir(), not
// the OS temp root, so it was never reachable here anyway.
//
// Named for what it is: a sandbox IDENTITY marker, not a location bound.
// validateWorkspace no longer requires a workspace to sit under the OS temp
// root, so nothing here implies one; rejectCleanRoomPath's prefix scan adds
// its own temp-root bound separately (local.go).
// Aliased to sandbox.WorkspacePrefix — the producer (sandbox.Sandbox) and
// both guards (sandbox.Teardown, validateWorkspace) read one constant so they
// cannot disagree about what a workspace looks like.
const sandboxPrefix = sandbox.WorkspacePrefix

// osTempDir is a seam over os.TempDir so the breadcrumb content check is
// testable against a redirected temp root.
var osTempDir = os.TempDir
