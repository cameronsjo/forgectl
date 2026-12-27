// Package ghcache is the on-disk cache that forgectl processes share for the
// GitHub reads behind a list a person or an agent looks at (forgectl#1299).
//
// One file holds one query's last good result, when it was fetched, and the
// category of the last failure. A fresh result is served from disk. A stale
// one is refetched by whichever process takes the entry's lock; the others
// keep showing the stale copy, marked stale. A failed fetch leaves the last
// good result in place and records why it failed beside it.
//
// Nothing that decides a merge, a review or a clone may read through here: a
// caller that needs the truth calls gh directly.
//
// Three rules keep the cache from leaking or lying:
//
//   - Only a query's own output is stored, after the caller's Validate has
//     accepted it, and only a failure's category. gh's stderr, which can carry
//     a token, never reaches the file.
//   - An entry is keyed by host and by the login gh has stored for that host,
//     so switching accounts never shows one account's rows to another. When a
//     token variable picks the identity instead, there is no login to key on
//     and the cache is bypassed; keying on the token would put a derivative of
//     it on disk.
//   - The cache is optional. Any trouble with the directory, a lock or an
//     entry means a direct gh call, never a failed command.
//
// GitHub sends no ETag on search results, and `gh repo list` is a GraphQL
// POST, so there is no conditional request to make: a refetch is a full one.
package ghcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghfail"
	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// The kinds of query whose lifetime can be configured (WithTTL).
const (
	KindPullRequests = "prs"
	KindRepoList     = "repos"
)

// How long each kind of result is served without asking GitHub again, unless
// WithTTL says otherwise.
const (
	// PullRequestTTL covers the @me pull-request searches. The search API
	// allows 30 requests a minute.
	PullRequestTTL = time.Minute
	// RepoListTTL covers an owner's repository list.
	RepoListTTL = 5 * time.Minute
	// LoginTTL covers "who am I". The answer is already part of the key, so
	// it changes only when the account is renamed.
	LoginTTL = 24 * time.Hour
)

const (
	// rateLimitBackoff is how long a rate-limited query is not retried.
	// Without it every pane that polls would keep spending the limit it is
	// already over. No other cause backs off: the operator may just have
	// fixed it.
	rateLimitBackoff = time.Minute
	// maxWait bounds waiting on GitHub, or on another process that is, when
	// there is an earlier result to show instead.
	maxWait = 30 * time.Second
	// lockPoll is how often a waiting process retries a held lock.
	lockPoll = 50 * time.Millisecond
	// maxEntryBytes bounds an entry, read or written.
	maxEntryBytes = 16 << 20
	// entryVersion is the entry's format. Another version reads as absent.
	entryVersion = 1
	// storedLoginTTL bounds in-process memoization of `gh config get user` so a
	// multi-query burst shares one lookup while an external `gh auth switch` or
	// `gh auth logout` is observed promptly.
	storedLoginTTL = 2 * time.Second
)

// Query is one gh read. Args is its argv after "gh".
type Query struct {
	// Kind prefixes the entry's file name: lowercase letters and dashes.
	Kind string
	// Host is the GitHub host the runner is pinned to.
	Host string
	Args []string
	TTL  time.Duration
	// Refresh asks GitHub even when the entry is fresh.
	Refresh bool
	// Validate accepts or refuses gh's output. Refused output is a failed
	// fetch and is not stored.
	Validate func(out string) error
}

// Failure is why the last fetch failed.
type Failure struct {
	Cause ghfail.Cause
	At    time.Time
}

// Err is the failure as an error ghfail can classify. Its text is fixed.
func (f *Failure) Err() error { return &ghfail.Categorized{Cause: f.Cause} }

// Freshness says how old a result is. The zero FetchedAt means there is no
// result.
type Freshness struct {
	FetchedAt time.Time
	// Stale is true when the result is past its TTL or the last attempt to
	// replace it failed.
	Stale bool
	// LastError is the last attempt's failure, nil when it succeeded.
	LastError *Failure
}

// Merge is the freshness of a view built from several results: the oldest
// fetch, stale if any is, and the latest failure.
func Merge(all ...Freshness) Freshness {
	var m Freshness
	for _, f := range all {
		if !f.FetchedAt.IsZero() && (m.FetchedAt.IsZero() || f.FetchedAt.Before(m.FetchedAt)) {
			m.FetchedAt = f.FetchedAt
		}
		m.Stale = m.Stale || f.Stale
		if f.LastError != nil && (m.LastError == nil || f.LastError.At.After(m.LastError.At)) {
			m.LastError = f.LastError
		}
	}
	return m
}

// AsOf formats a fetch time for a person: the local clock time, with the date
// when that is not today.
func AsOf(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// Cache is one cache directory. A nil Cache calls gh directly.
type Cache struct {
	// base is the parent of the "gh" directory the entries are in.
	base string
	now  func() time.Time
	// waits is set on WaitForRefetch's copy.
	waits bool
	// ttls replaces a query's own TTL, by Kind (WithTTL). Never modified once
	// set, because copies share it.
	ttls map[string]time.Duration
	// logins memoizes storedLogin per host across reads in this process, shared
	// across WithTTL and WaitForRefetch copies.
	logins *loginCache
}

type loginCache struct {
	mu       sync.Mutex
	byHost   map[string]cachedLoginEntry
	inflight map[string]*inflightLogin
}

type cachedLoginEntry struct {
	login string
	at    time.Time
}

type inflightLogin struct {
	done  chan struct{}
	login string
}

func newLoginCache() *loginCache {
	return &loginCache{
		byHost:   map[string]cachedLoginEntry{},
		inflight: map[string]*inflightLogin{},
	}
}

// WithTTL is c with ttl in place of the TTL of every query of that kind. A ttl
// of 0 changes nothing.
func (c *Cache) WithTTL(kind string, ttl time.Duration) *Cache {
	if c == nil || ttl == 0 {
		return c
	}
	w := *c
	w.ttls = maps.Clone(c.ttls)
	if w.ttls == nil {
		w.ttls = map[string]time.Duration{}
	}
	w.ttls[kind] = ttl
	return &w
}

// WaitForRefetch is c for a caller that cannot say a result is stale. When
// another process is refetching a stale result, it waits for that one, as a
// refresh does, instead of returning the stale result at once.
func (c *Cache) WaitForRefetch() *Cache {
	if c == nil {
		return nil
	}
	w := *c
	w.waits = true
	return &w
}

// Default is the user's cache: $XDG_CACHE_HOME/forgectl/gh, or
// ~/.cache/forgectl/gh. A relative XDG_CACHE_HOME is ignored, as the base
// directory specification asks. It is nil when there is no home directory.
func Default() *Cache {
	root := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return nil
		}
		root = filepath.Join(home, ".cache")
	}
	return New(filepath.Join(root, "forgectl"))
}

// New is a cache whose entries are in base/gh.
func New(base string) *Cache {
	return &Cache{base: filepath.Clean(base), now: time.Now, logins: newLoginCache()}
}

// entry is the file format. Output is gh's stdout for the query, "" with a
// zero FetchedAt when no fetch has succeeded yet.
type entry struct {
	Version   int           `json:"version"`
	FetchedAt time.Time     `json:"fetched_at"`
	Output    string        `json:"output"`
	LastError *entryFailure `json:"last_error,omitempty"`
}

type entryFailure struct {
	Cause string    `json:"cause"`
	At    time.Time `json:"at"`
}

func (e entry) hasData() bool { return !e.FetchedAt.IsZero() }

func (e entry) failure() *Failure {
	if e.LastError == nil {
		return nil
	}
	return &Failure{Cause: ghfail.ParseCode(e.LastError.Cause), At: e.LastError.At}
}

// fresh reports whether e can be served without asking GitHub. A result whose
// replacement failed is not fresh, so the next run tries again. A fetch time
// ahead of the clock is not fresh, so a clock set back cannot pin an entry.
func (e entry) fresh(now time.Time, ttl time.Duration) bool {
	age := now.Sub(e.FetchedAt)
	return e.hasData() && e.LastError == nil && age >= 0 && age < ttl
}

// during reports whether t is between start and now. A time ahead of the clock
// is not, for the reason fresh gives.
func during(t, start, now time.Time) bool { return !t.Before(start) && !t.After(now) }

// backingOff reports whether e's last fetch was rate limited too recently to
// try again.
func (e entry) backingOff(now time.Time) bool {
	f := e.failure()
	if f == nil || f.Cause != ghfail.RateLimited {
		return false
	}
	age := now.Sub(f.At)
	return age >= 0 && age < rateLimitBackoff
}

// serve is what a caller gets from e without a fetch: the result with its
// freshness, or the recorded failure when there is no result.
func (e entry) serve(now time.Time, ttl time.Duration) (string, Freshness, error) {
	f := Freshness{FetchedAt: e.FetchedAt, LastError: e.failure()}
	f.Stale = !e.fresh(now, ttl)
	if !e.hasData() {
		if f.LastError == nil {
			return "", f, errors.New("ghcache: empty entry")
		}
		return "", f, f.LastError.Err()
	}
	return e.Output, f, nil
}

// Read answers q from the cache or from gh. run must be pinned to q.Host.
//
// An error means there is no result to show, and the Freshness then carries
// only the failure. A result that could not be refreshed is not an error: its
// Freshness has Stale and LastError set.
func (c *Cache) Read(ctx context.Context, run exec.Runner, q Query) (string, Freshness, error) {
	if c == nil {
		return live(ctx, run, q, time.Now)
	}
	if ttl, ok := c.ttls[q.Kind]; ok {
		q.TTL = ttl
	}
	login := c.cachedLogin(ctx, run, q.Host, q.Refresh)
	if login == "" {
		return live(ctx, run, q, c.now)
	}
	st, err := openStore(c.base, entryName(q, login))
	if err != nil {
		slog.Debug("GitHub cache unavailable; asking GitHub.", "error", err)
		return live(ctx, run, q, c.now)
	}
	defer st.close()

	start := c.stamp()
	e := c.read(st, q)
	if !q.Refresh && (e.fresh(start, q.TTL) || e.backingOff(start)) {
		return e.serve(start, q.TTL)
	}

	// With something to show, waiting is bounded: by maxWait, and inside the
	// caller's own deadline, so a caller that gives up at its deadline gets
	// the earlier result before then rather than nothing.
	wait, cancel := waitContext(ctx, e.hasData())
	defer cancel()

	waited := false
	unlock, locked, err := st.tryLock()
	if err == nil && !locked {
		if e.hasData() && !q.Refresh && !c.waits {
			return e.serve(start, q.TTL) // another process is refetching it
		}
		waited = true
		unlock, locked, err = waitLock(wait, st)
		if err == nil && !locked {
			switch {
			case ctx.Err() != nil:
				return "", failed(ctx.Err(), c.now), ctx.Err()
			case e.hasData():
				out, f, err := e.serve(c.stamp(), q.TTL)
				// This caller asked for a newer result and did not get one, so
				// it says so. Nothing is recorded: the other process may yet
				// succeed.
				f.Stale = true
				f.LastError = &Failure{Cause: ghfail.Timeout, At: c.stamp()}
				return out, f, err
			}
			return live(ctx, run, q, c.now)
		}
	}
	if err != nil {
		slog.Debug("GitHub cache lock unavailable; asking GitHub.", "error", err)
		return live(ctx, run, q, c.now)
	}
	defer unlock()

	// Another process may have finished between the read and the lock. Its
	// answer will do when it is fresh, or, for a refresh, when that fetch
	// began after this call did. So will its failure: asking again at once
	// would queue every waiter behind the same timeout.
	before := e.FetchedAt
	e = c.read(st, q)
	now := c.stamp()
	if !q.Refresh && e.hasData() && e.LastError == nil && e.FetchedAt.After(before) && !e.FetchedAt.After(now) {
		// It arrived during this call, so it is current even when the fetch
		// took longer than a short TTL. Judging it by the TTL would make every
		// waiter ask again in turn.
		return e.Output, Freshness{FetchedAt: e.FetchedAt}, nil
	}
	switch {
	case !q.Refresh && e.fresh(now, q.TTL),
		q.Refresh && e.hasData() && e.LastError == nil && during(e.FetchedAt, start, now),
		e.LastError != nil && during(e.LastError.At, start, now):
		return e.serve(now, q.TTL)
	}

	out, f, err := live(wait, run, q, c.now)
	if storedLogin(ctx, run, q.Host) != login {
		c.invalidateLogin(q.Host)
		// The account changed while gh ran, so this may be the other one's
		// answer. It is still what gh says now, but it belongs to no entry.
		return out, f, err
	}
	if err == nil {
		c.write(st, entry{Version: entryVersion, FetchedAt: f.FetchedAt, Output: out})
		return out, f, nil
	}
	if ctx.Err() != nil {
		// The caller stopped waiting, which says nothing about GitHub.
		return "", f, err
	}
	e.Version = entryVersion
	e.LastError = &entryFailure{Cause: f.LastError.Cause.Code(), At: f.LastError.At}
	// Waiting for the lock may have left this fetch too little time. A timeout
	// then is this caller's own, and not worth telling every other process.
	if !waited || f.LastError.Cause != ghfail.Timeout {
		c.write(st, e)
	}
	if !e.hasData() {
		return "", f, err
	}
	slog.Warn("GitHub refresh failed; serving the last good result.", "kind", q.Kind, "cause", f.LastError.Cause.Code())
	return e.serve(c.stamp(), q.TTL)
}

// stamp is the time as an entry stores it: UTC with no monotonic reading, so a
// value compares the same before and after a round trip through the file.
func (c *Cache) stamp() time.Time { return stamp(c.now) }

func stamp(now func() time.Time) time.Time { return now().UTC().Round(0) }

// live calls gh. FetchedAt is when the call began: a change made on GitHub
// while it ran may be missing from the answer.
func live(ctx context.Context, run exec.Runner, q Query, now func() time.Time) (string, Freshness, error) {
	began := stamp(now)
	out, err := run.Run(ctx, "gh", q.Args...)
	if err == nil && q.Validate != nil {
		err = q.Validate(out)
	}
	if err != nil {
		return "", failed(err, now), err
	}
	return out, Freshness{FetchedAt: began}, nil
}

// failed is the freshness of a read that has no result.
func failed(err error, now func() time.Time) Freshness {
	return Freshness{Stale: true, LastError: &Failure{Cause: ghfail.Classify(err), At: stamp(now)}}
}

// waitContext bounds a refetch by maxWait, and by three quarters of the time
// ctx has left, when bounded is set.
func waitContext(ctx context.Context, bounded bool) (context.Context, context.CancelFunc) {
	if !bounded {
		return context.WithCancel(ctx)
	}
	limit := maxWait
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)*3/4)
	}
	return context.WithTimeout(ctx, limit)
}

// waitLock polls for st's lock until ctx ends or maxWait passes.
func waitLock(ctx context.Context, st *store) (unlock func(), ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, false, nil
		case <-tick.C:
			if unlock, ok, err := st.tryLock(); ok || err != nil {
				return unlock, ok, err
			}
		}
	}
}

// read is the entry on disk, or an empty one when it is absent, unreadable,
// from another version, or no longer passes the query's own check.
func (c *Cache) read(st *store, q Query) entry {
	b, err := st.read()
	if err != nil {
		slog.Debug("Ignoring an unreadable GitHub cache entry.", "kind", q.Kind, "error", err)
		return entry{}
	}
	var e entry
	if len(b) == 0 || json.Unmarshal(b, &e) != nil || e.Version != entryVersion {
		return entry{}
	}
	if e.hasData() && q.Validate != nil && q.Validate(e.Output) != nil {
		return entry{}
	}
	return e
}

func (c *Cache) write(st *store, e entry) {
	// termsafe:allow-raw-json a private cache file, not terminal output; the reader treats it as gh's own output
	b, err := json.Marshal(e)
	if err == nil && len(b) > maxEntryBytes {
		err = errors.New("entry is too large")
	}
	if err == nil {
		err = st.write(b)
	}
	if err != nil {
		slog.Debug("Failed to save a GitHub cache entry.", "error", err)
	}
}

// entryName is the entry's file name: the kind, then a digest of everything
// that decides the answer.
func entryName(q Query, login string) string {
	// termsafe:allow-raw-json digest input, never output
	id, _ := json.Marshal([]any{q.Host, strings.ToLower(login), q.Args}) //nolint:errchkjson // strings always marshal
	sum := sha256.Sum256(id)
	return q.Kind + "-" + hex.EncodeToString(sum[:16])
}

const defaultHost = "github.com"

var loginRe = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

// cachedLogin returns the memoized storedLogin for host on c within
// storedLoginTTL, coalescing concurrent lookups in this process so a multi-query
// warm read spawns at most one `gh config get user` subprocess. Refresh queries
// bypass and replace any cached entry immediately, and environment token
// overrides on github.com are checked first in memory.
func (c *Cache) cachedLogin(ctx context.Context, run exec.Runner, host string, refresh bool) string {
	if host == defaultHost && ghfail.TokenFromEnv() != "" {
		return ""
	}
	lc := c.logins
	if lc == nil {
		return storedLogin(ctx, run, host)
	}
	now := c.stamp()
	lc.mu.Lock()
	if refresh {
		delete(lc.byHost, host)
	} else if entry, ok := lc.byHost[host]; ok {
		if age := now.Sub(entry.at); age >= 0 && age < storedLoginTTL {
			lc.mu.Unlock()
			return entry.login
		}
	}
	if call, ok := lc.inflight[host]; ok {
		lc.mu.Unlock()
		select {
		case <-call.done:
			return call.login
		case <-ctx.Done():
			return ""
		}
	}
	call := &inflightLogin{done: make(chan struct{})}
	lc.inflight[host] = call
	lc.mu.Unlock()

	login := storedLogin(ctx, run, host)
	at := c.stamp()

	lc.mu.Lock()
	delete(lc.inflight, host)
	if ctx.Err() == nil {
		lc.byHost[host] = cachedLoginEntry{login: login, at: at}
	}
	call.login = login
	close(call.done)
	lc.mu.Unlock()
	return login
}

func (c *Cache) invalidateLogin(host string) {
	if c == nil || c.logins == nil {
		return
	}
	c.logins.mu.Lock()
	delete(c.logins.byHost, host)
	c.logins.mu.Unlock()
}

// storedLogin is the login gh has stored as active for host, read from gh's
// own config with no network call. It is "" when a token variable supplies the
// identity (only on github.com: the pinned runner removes those variables on
// any other host) or when gh is signed out.
func storedLogin(ctx context.Context, run exec.Runner, host string) string {
	if host == defaultHost && ghfail.TokenFromEnv() != "" {
		return ""
	}
	out, err := run.Run(ctx, "gh", "config", "get", "user", "--host", host)
	if err != nil {
		return ""
	}
	login := strings.TrimSpace(out)
	if !loginRe.MatchString(login) {
		return ""
	}
	return login
}
