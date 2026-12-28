//go:build unix

package ghcache

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghfail"
)

// fakeGH answers `gh config get user` with login, and every other call with
// answer. It counts the calls that would reach GitHub.
type fakeGH struct {
	exec.Runner
	login       string
	answer      func(ctx context.Context) (string, error)
	onConfig    func()
	calls       atomic.Int32
	configCalls atomic.Int32
}

func (f *fakeGH) Run(ctx context.Context, _ string, args ...string) (string, error) {
	if args[0] == "config" {
		f.configCalls.Add(1)
		if f.onConfig != nil {
			f.onConfig()
		}
		if f.login == "" {
			return "", errors.New("could not find key")
		}
		return f.login, nil
	}
	f.calls.Add(1)
	return f.answer(ctx)
}

func says(out string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return out, nil }
}

func fails(stderr string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		return "", &exec.CommandError{Name: "gh", Stderr: stderr, ExitCode: 1}
	}
}

const secretStderr = "HTTP 403: API rate limit exceeded; token ghp_SECRETVALUE" //nolint:gosec // G101: a fake token in fake gh output

type rig struct {
	*Cache
	gh    *fakeGH
	clock time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	r := &rig{
		Cache: New(filepath.Join(t.TempDir(), "forgectl")),
		gh:    &fakeGH{login: "octo", answer: says(`["one"]`)},
		clock: time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC),
	}
	r.now = func() time.Time { return r.clock }
	return r
}

func query() Query {
	return Query{
		Kind: "prs", Host: "github.com", Args: []string{"search", "prs"}, TTL: time.Minute,
		Validate: func(out string) error {
			var v []string
			return json.Unmarshal([]byte(out), &v)
		},
	}
}

func (r *rig) must(t *testing.T, q Query) (string, Freshness) {
	t.Helper()
	out, f, err := r.Read(t.Context(), r.gh, q)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return out, f
}

// files is every file in the cache directory, by name.
func (r *rig) files(t *testing.T) map[string]string {
	t.Helper()
	got := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(r.base, "gh"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(r.base, "gh", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()] = string(b)
	}
	return got
}

func TestRead_ServesAFreshEntryAndRefetchesAStaleOne(t *testing.T) {
	r := newRig(t)
	began := r.clock
	r.must(t, query())
	r.gh.answer = says(`["two"]`)

	r.clock = began.Add(59 * time.Second)
	out, f := r.must(t, query())
	if out != `["one"]` || !f.FetchedAt.Equal(began) || f.Stale || r.gh.calls.Load() != 1 {
		t.Fatalf("fresh read = %q %+v after %d calls, want the first answer from one call", out, f, r.gh.calls.Load())
	}

	r.clock = began.Add(time.Minute)
	out, f = r.must(t, query())
	if out != `["two"]` || !f.FetchedAt.Equal(r.clock) || f.Stale || r.gh.calls.Load() != 2 {
		t.Fatalf("read past the TTL = %q %+v after %d calls, want a refetch", out, f, r.gh.calls.Load())
	}
}

func TestRead_RefreshAsksEvenWhenFresh(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.gh.answer = says(`["two"]`)
	r.clock = r.clock.Add(time.Second)
	q := query()
	q.Refresh = true
	if out, _ := r.must(t, q); out != `["two"]` {
		t.Fatalf("refresh = %q, want the new answer", out)
	}
	if out, _ := r.must(t, query()); out != `["two"]` {
		t.Fatalf("read after a refresh = %q, want what it saved", out)
	}
}

// A failed fetch keeps the last good result and records only the cause: gh's
// stderr can hold a token and must not reach the disk.
func TestRead_AFailureKeepsTheLastGoodResult(t *testing.T) {
	r := newRig(t)
	began := r.clock
	r.must(t, query())
	r.gh.answer = fails(secretStderr)
	r.clock = began.Add(time.Hour)

	out, f := r.must(t, query())
	if out != `["one"]` || !f.FetchedAt.Equal(began) || !f.Stale {
		t.Fatalf("read after a failure = %q %+v, want the first answer, stale", out, f)
	}
	if f.LastError == nil || f.LastError.Cause != ghfail.RateLimited || !f.LastError.At.Equal(r.clock) {
		t.Fatalf("LastError = %+v, want rate limited now", f.LastError)
	}
	for name, body := range r.files(t) {
		if strings.Contains(body, "SECRETVALUE") || strings.Contains(body, "HTTP 403") {
			t.Errorf("%s holds gh's stderr: %s", name, body)
		}
	}

	r.gh.answer = says(`["two"]`)
	r.clock = r.clock.Add(rateLimitBackoff)
	if out, f := r.must(t, query()); out != `["two"]` || f.LastError != nil || f.Stale {
		t.Fatalf("read after recovery = %q %+v, want the new answer with no error", out, f)
	}
}

func TestRead_OnlyARateLimitIsNotRetriedAtOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		stderr string
		calls  int32
	}{
		"rate limited":  {"API rate limit exceeded", 1},
		"not signed in": {"run: gh auth login", 2},
		"unreachable":   {"error connecting to api.github.com", 2},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.gh.answer = fails(tc.stderr)
			var causes [2]ghfail.Cause
			for i := range causes {
				_, f, err := r.Read(t.Context(), r.gh, query())
				if err == nil || f.LastError == nil || !f.FetchedAt.IsZero() {
					t.Fatalf("Read %d = %+v, %v; want an error and no result", i, f, err)
				}
				causes[i] = ghfail.Classify(err)
				r.clock = r.clock.Add(15 * time.Second)
			}
			if causes[0] != causes[1] {
				t.Errorf("causes = %v, want the recorded one repeated", causes)
			}
			if got := r.gh.calls.Load(); got != tc.calls {
				t.Errorf("gh ran %d time(s), want %d", got, tc.calls)
			}
		})
	}
}

func TestRead_RefusedOutputIsAFailureAndIsNotStored(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.gh.answer = says("<html>proxy login</html>")
	r.clock = r.clock.Add(time.Hour)
	if out, f := r.must(t, query()); out != `["one"]` || f.LastError == nil {
		t.Fatalf("read = %q %+v, want the last good result and an error", out, f)
	}
	for name, body := range r.files(t) {
		if strings.Contains(body, "proxy login") {
			t.Errorf("%s holds the refused output", name)
		}
	}
}

// Two accounts never share an entry, and with no stored login to key on
// nothing is read or written.
func TestRead_KeysOnTheStoredLogin(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.clock = r.clock.Add(storedLoginTTL)
	r.gh.login, r.gh.answer = "other", says(`["theirs"]`)
	if out, _ := r.must(t, query()); out != `["theirs"]` {
		t.Fatalf("second account read %q, want its own answer", out)
	}

	before := len(r.files(t))
	r.clock = r.clock.Add(storedLoginTTL)
	r.gh.login = ""
	calls := r.gh.calls.Load()
	r.must(t, query())
	r.must(t, query())
	if got := r.gh.calls.Load() - calls; got != 2 {
		t.Errorf("signed out: gh ran %d time(s) for two reads, want 2", got)
	}
	r.clock = r.clock.Add(storedLoginTTL)
	r.gh.login = "octo"
	t.Setenv("GH_TOKEN", "ghp_SECRETVALUE")
	calls = r.gh.calls.Load()
	r.must(t, query())
	if got := r.gh.calls.Load() - calls; got != 1 {
		t.Errorf("GH_TOKEN set: gh ran %d time(s), want 1", got)
	}
	if after := len(r.files(t)); after != before {
		t.Errorf("files went from %d to %d with no login to key on", before, after)
	}
}

func TestRead_MemoizesStoredLoginInProcess(t *testing.T) {
	r := newRig(t)
	// First cold read looks up the login once before the lock and once after
	// live() to detect mid-fetch account switches.
	r.must(t, query())
	afterCold := r.gh.configCalls.Load()
	if afterCold != 2 {
		t.Fatalf("cold read configCalls = %d, want 2", afterCold)
	}

	// Subsequent warm hits within storedLoginTTL — including WithTTL and
	// WaitForRefetch copies — spawn zero `gh config get user` subprocesses.
	r.clock = r.clock.Add(time.Second)
	for range 5 {
		if out, f := r.must(t, query()); out != `["one"]` || f.Stale {
			t.Fatalf("warm read = %q %+v", out, f)
		}
	}
	for _, c := range []*Cache{r.WithTTL("prs", time.Minute), r.WaitForRefetch()} {
		out, f, err := c.Read(t.Context(), r.gh, query())
		if err != nil || out != `["one"]` || f.Stale {
			t.Fatalf("derived cache read = %q %+v, %v", out, f, err)
		}
	}
	if got := r.gh.configCalls.Load() - afterCold; got != 0 {
		t.Fatalf("warm cache hits ran `gh config` %d time(s), want 0", got)
	}
	if got := r.gh.calls.Load(); got != 1 {
		t.Fatalf("live gh calls = %d, want 1", got)
	}

	// Concurrent warm reads on a fresh Cache instance coalesce their initial
	// login lookup into a single `gh config get user` call.
	fresh := New(r.base)
	fresh.now = r.now
	r.gh.onConfig = func() { time.Sleep(25 * time.Millisecond) }
	beforeConcurrent := r.gh.configCalls.Load()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			out, f, err := fresh.Read(t.Context(), r.gh, query())
			if err != nil || out != `["one"]` || f.Stale {
				t.Errorf("concurrent warm read = %q %+v, %v", out, f, err)
			}
		})
	}
	wg.Wait()
	r.gh.onConfig = nil
	if got := r.gh.configCalls.Load() - beforeConcurrent; got != 1 {
		t.Fatalf("concurrent warm reads ran `gh config` %d time(s), want 1", got)
	}

	// Refresh=true bypasses the cached login immediately even inside
	// storedLoginTTL so `gh auth switch` is observed on an explicit refresh.
	r.gh.login, r.gh.answer = "other", says(`["theirs"]`)
	refQ := query()
	refQ.Refresh = true
	if out, _ := r.must(t, refQ); out != `["theirs"]` {
		t.Fatalf("refresh after account switch inside storedLoginTTL = %q, want [\"theirs\"]", out)
	}
}

// hold takes q's lock as another process would, and returns its release and a
// function that saves an entry.
func (r *rig) hold(t *testing.T, q Query) (release func(), save func(entry)) {
	t.Helper()
	st, err := openStore(r.base, entryName(q, r.gh.login))
	if err != nil {
		t.Fatal(err)
	}
	unlock, ok, err := st.tryLock()
	if !ok || err != nil {
		t.Fatalf("tryLock = %v, %v", ok, err)
	}
	t.Cleanup(st.close)
	return unlock, func(e entry) { r.write(st, e) }
}

func TestRead_ServesStaleWhileAnotherProcessRefetches(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.clock = r.clock.Add(time.Hour)
	release, _ := r.hold(t, query())
	defer release()
	out, f := r.must(t, query())
	if out != `["one"]` || !f.Stale || f.LastError != nil || r.gh.calls.Load() != 1 {
		t.Fatalf("read under another's lock = %q %+v after %d calls, want the stale answer and no call", out, f, r.gh.calls.Load())
	}
}

// A caller that asked for a newer result, or cannot say that this one is stale,
// waits for the holder. If the wait runs out it gets the stale result with the
// reason, and the entry does not record it.
func TestRead_AWaitForTheHolderThatRunsOutIsATimeout(t *testing.T) {
	refresh := query()
	refresh.Refresh = true
	for name, q := range map[string]Query{"waiting": query(), "refresh": refresh} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.must(t, query())
			r.clock = r.clock.Add(time.Hour)
			release, _ := r.hold(t, query())
			defer release()
			c := r.Cache
			if !q.Refresh {
				c = c.WaitForRefetch()
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, f, err := c.Read(ctx, r.gh, q)
			if err != nil || out != `["one"]` || !f.Stale || f.LastError == nil || f.LastError.Cause != ghfail.Timeout {
				t.Fatalf("Read = %q %+v, %v; want the stale answer and a timeout", out, f, err)
			}
			if _, f := r.must(t, query()); f.LastError != nil {
				t.Errorf("the entry records %+v, want nothing", f.LastError)
			}
		})
	}
}

// With nothing to show, a process waits for the one already asking, and takes
// its answer or its failure rather than asking again.
func TestRead_AColdReadWaitsForTheHolder(t *testing.T) {
	for name, tc := range map[string]struct {
		saved func(now time.Time) entry
		out   string
		cause ghfail.Cause
	}{
		"answer": {func(now time.Time) entry {
			return entry{Version: entryVersion, FetchedAt: now, Output: `["theirs"]`}
		}, `["theirs"]`, 0},
		"failure": {func(now time.Time) entry {
			return entry{Version: entryVersion, LastError: &entryFailure{Cause: "timeout", At: now}}
		}, "", ghfail.Timeout},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			release, save := r.hold(t, query())
			go func() {
				time.Sleep(3 * lockPoll)
				save(tc.saved(r.clock))
				release()
			}()
			out, _, err := r.Read(t.Context(), r.gh, query())
			if out != tc.out || (err != nil) != (tc.out == "") {
				t.Fatalf("Read = %q, %v; want %q", out, err, tc.out)
			}
			if err != nil && ghfail.Classify(err) != tc.cause {
				t.Errorf("cause = %v, want %v", ghfail.Classify(err), tc.cause)
			}
			if got := r.gh.calls.Load(); got != 0 {
				t.Errorf("gh ran %d time(s), want 0", got)
			}
		})
	}
}

// A caller that gives up at its deadline still gets the earlier result before
// then when GitHub hangs.
func TestRead_AHungRefetchEndsBeforeTheCallersDeadline(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.clock = r.clock.Add(time.Hour)
	r.gh.answer = func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	out, f, err := r.Read(ctx, r.gh, query())
	if err != nil || ctx.Err() != nil || out != `["one"]` {
		t.Fatalf("Read = %q, %v with ctx %v; want the stale answer in time", out, err, ctx.Err())
	}
	if f.LastError == nil || f.LastError.Cause != ghfail.Timeout {
		t.Errorf("LastError = %+v, want a timeout", f.LastError)
	}
}

func TestRead_ACancelledCallRecordsNothing(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	r.clock = r.clock.Add(time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	r.gh.answer = func(context.Context) (string, error) {
		cancel()
		return "", context.Canceled
	}
	if _, _, err := r.Read(ctx, r.gh, query()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read = %v, want canceled", err)
	}
	for name, body := range r.files(t) {
		if strings.Contains(body, "last_error") {
			t.Errorf("%s records the cancel: %s", name, body)
		}
	}
}

// Trouble with the cache itself means a direct call, at once.
func TestRead_AnUnusableCacheAsksGitHub(t *testing.T) {
	lockName := entryName(query(), "octo") + ".lock"
	for name, breakIt := range map[string]func(t *testing.T, r *rig){
		"base is a file": func(t *testing.T, r *rig) {
			if err := os.WriteFile(r.base, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"directory is a symlink": func(t *testing.T, r *rig) {
			if err := os.Mkdir(r.base, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), filepath.Join(r.base, "gh")); err != nil {
				t.Fatal(err)
			}
		},
		"lock is a directory": func(t *testing.T, r *rig) {
			if err := os.MkdirAll(filepath.Join(r.base, "gh", lockName), 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			breakIt(t, r)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, _, err := r.Read(ctx, r.gh, query())
			if err != nil || out != `["one"]` {
				t.Fatalf("Read = %q, %v; want gh's answer", out, err)
			}
		})
	}
}

func TestRead_ADamagedEntryIsAMiss(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":        "{",
		"other version":   `{"version":99,"fetched_at":"2026-12-23T14:00:00Z","output":"[\"old\"]"}`,
		"refused output":  `{"version":1,"fetched_at":"2026-12-23T14:00:00Z","output":"nope"}`,
		"from the future": `{"version":1,"fetched_at":"2027-12-23T14:00:00Z","output":"[\"old\"]"}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.must(t, query())
			path := filepath.Join(r.base, "gh", entryName(query(), "octo")+".json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, _ := r.must(t, query()); out != `["one"]` {
				t.Fatalf("Read = %q, want gh's answer", out)
			}
		})
	}
}

func TestRead_FilesArePrivate(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	dir := filepath.Join(r.base, "gh")
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %v, %v; want 0700", info, err)
	}
	for name := range r.files(t) {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, %v; want 0600", name, info, err)
		}
	}
}

func TestDefault_IgnoresARelativeCacheHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{
		"":         filepath.Join(home, ".cache", "forgectl"),
		"relative": filepath.Join(home, ".cache", "forgectl"),
		"/x/cache": "/x/cache/forgectl",
	} {
		t.Setenv("XDG_CACHE_HOME", in)
		if got := Default().base; got != want {
			t.Errorf("XDG_CACHE_HOME=%q: base = %q, want %q", in, got, want)
		}
	}
}

func TestMergeAndAsOf(t *testing.T) {
	now := time.Date(2026, 12, 23, 14, 2, 0, 0, time.Local)
	old := Freshness{FetchedAt: now.Add(-24 * time.Hour), Stale: true, LastError: &Failure{Cause: ghfail.Timeout, At: now}}
	m := Merge(Freshness{FetchedAt: now}, old, Freshness{LastError: &Failure{Cause: ghfail.Other, At: now.Add(-time.Hour)}})
	if !m.FetchedAt.Equal(old.FetchedAt) || !m.Stale || m.LastError.Cause != ghfail.Timeout {
		t.Errorf("Merge = %+v, want the oldest fetch, stale, the latest failure", m)
	}
	if got := AsOf(now, now); got != "14:02" {
		t.Errorf("AsOf today = %q", got)
	}
	if got := AsOf(old.FetchedAt, now); got != "2026-12-22 14:02" {
		t.Errorf("AsOf yesterday = %q", got)
	}
}

// A failed refresh over a result still inside its TTL is retried by the next
// run, which clears it.
func TestRead_AFailedRefreshIsRetriedAtOnce(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	q := query()
	q.Refresh = true
	r.gh.answer = fails("error connecting to api.github.com")
	r.clock = r.clock.Add(time.Second)
	if _, f := r.must(t, q); f.LastError == nil || !f.Stale {
		t.Fatalf("failed refresh = %+v, want stale with an error", f)
	}
	r.gh.answer = says(`["two"]`)
	r.clock = r.clock.Add(time.Second)
	if out, f := r.must(t, query()); out != `["two"]` || f.LastError != nil || f.Stale {
		t.Fatalf("next run = %q %+v, want a new answer", out, f)
	}
}

func TestRead_AClockSetBackPinsNothing(t *testing.T) {
	for name, first := range map[string]func(context.Context) (string, error){
		"result":  says(`["one"]`),
		"failure": fails("error connecting to api.github.com"),
	} {
		for _, refresh := range []bool{false, true} {
			r := newRig(t)
			r.gh.answer = first
			_, _, _ = r.Read(t.Context(), r.gh, query())
			r.clock = r.clock.Add(-time.Hour)
			r.gh.answer = says(`["two"]`)
			q := query()
			q.Refresh = refresh
			if out, _ := r.must(t, q); out != `["two"]` {
				t.Errorf("%s from the future, refresh %v: %q, want a new answer", name, refresh, out)
			}
		}
	}
}

func TestRead_AnAccountSwitchMidFetchSavesNothing(t *testing.T) {
	r := newRig(t)
	r.gh.answer = func(context.Context) (string, error) {
		r.gh.login = "other"
		return `["theirs"]`, nil
	}
	r.must(t, query())
	r.gh.login, r.gh.answer = "octo", says(`["ours"]`)
	if out, _ := r.must(t, query()); out != `["ours"]` {
		t.Fatalf("first account read %q, want its own answer", out)
	}
}

// A refresh that spent its time waiting for another process does not record
// its own timeout over that process's good result.
func TestRead_ATimeoutAfterALockWaitIsNotRecorded(t *testing.T) {
	r := newRig(t)
	r.must(t, query())
	saved := r.clock.Add(time.Second)
	r.clock = r.clock.Add(2 * time.Second)
	release, save := r.hold(t, query())
	go func() {
		time.Sleep(3 * lockPoll)
		save(entry{Version: entryVersion, FetchedAt: saved, Output: `["holder"]`})
		release()
	}()
	r.gh.answer = func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	q := query()
	q.Refresh = true
	out, f, err := r.Read(ctx, r.gh, q)
	if err != nil || out != `["holder"]` || f.LastError == nil {
		t.Fatalf("refresh = %q %+v, %v; want the holder's rows and a timeout", out, f, err)
	}
	if out, f := r.must(t, query()); out != `["holder"]` || f.Stale || f.LastError != nil {
		t.Fatalf("next reader = %q %+v, want the holder's result, fresh", out, f)
	}
}

// A lifetime can be configured below the length of a gh call, so the answer a
// process waited for can be past it on arrival. It is still used: otherwise
// every waiter would ask again, one after another.
func TestRead_AWaiterUsesTheAnswerItWaitedForHoweverShortTheLifetime(t *testing.T) {
	r := newRig(t)
	r.now = time.Now
	started := make(chan struct{}, 2)
	r.gh.answer = func(context.Context) (string, error) {
		started <- struct{}{}
		time.Sleep(300 * time.Millisecond)
		return `["one"]`, nil
	}
	c := r.WithTTL("prs", time.Millisecond)
	first := make(chan error, 1)
	go func() {
		_, _, err := c.Read(t.Context(), r.gh, query())
		first <- err
	}()
	<-started
	out, f, err := c.Read(t.Context(), r.gh, query())
	if err != nil || out != `["one"]` || f.Stale || f.LastError != nil {
		t.Errorf("waiter got %q, %+v, %v; want the first process's answer, not stale", out, f, err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if got := r.gh.calls.Load(); got != 1 {
		t.Errorf("GitHub was asked %d times, want once", got)
	}
	if _, _, err := c.Read(t.Context(), r.gh, query()); err != nil || r.gh.calls.Load() != 2 {
		t.Errorf("a later read = %v after %d calls, want a new call", err, r.gh.calls.Load())
	}
}
