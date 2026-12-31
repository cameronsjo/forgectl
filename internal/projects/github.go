package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/ghfail"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// ownerListResult is one owner's repo-list outcome, held only long enough to
// fold it in input order. The error stays internal: it is reduced to a
// categorical note before anything reaches a human sink.
type ownerListResult struct {
	repos []Repo
	fresh ghcache.Freshness
	err   error
}

// githubList returns structured records for every repo owned by the resolved
// owner set, plus one categorical note per owner whose query failed.
//
// configured is the low-trust [projects].owners list. Empty means "whoever is
// authenticated on GitHub.com", resolved once. Resolution happens in full
// before any repo query, so a malformed owner anywhere in the list means zero
// queries rather than a silently narrowed inventory.
//
// A partial failure is not an error: healthy owners' repos come back with a
// note naming each failed owner. Only an every-owner failure returns an error,
// and neither the notes nor that error ever carry raw gh output — gh stderr
// can hold tokens and terminal control sequences, and these strings end up on
// a terminal.
//
// cache is nil for a live listing; refresh asks GitHub even when the cached
// listing is fresh. The Freshness covers every owner.
func githubList(ctx context.Context, run exec.Runner, cache *ghcache.Cache, refresh bool, configured []string, host string) ([]Repo, []string, ghcache.Freshness, error) {
	owners, err := githubauth.ResolveOwnersCached(ctx, run, cache, refresh, configured, host)
	if err != nil {
		slog.Warn("Failed to resolve GitHub owners.", "configured", len(configured), "error", err)
		fresh := ghcache.Freshness{Stale: true, LastError: &ghcache.Failure{Cause: ghfail.Classify(err), At: time.Now().UTC()}}
		return nil, []string{ownersNote(err, host)}, fresh, err
	}

	results := fanOut(owners, func(owner string) ownerListResult {
		repos, fresh, err := cachedListOrg(ctx, run, cache, refresh, owner, host)
		return ownerListResult{repos: repos, fresh: fresh, err: err}
	})

	var (
		repos  []Repo
		notes  []string
		fresh  ghcache.Freshness
		failed int
	)
	for i, res := range results {
		fresh = ghcache.Merge(fresh, res.fresh)
		if res.err != nil {
			failed++
			slog.Warn("GitHub owner query degraded.", "owner", owners[i], "error", res.err)
			notes = append(notes, ghfail.Note("github("+owners[i]+")", res.err, host))
			continue
		}
		if last := res.fresh.LastError; last != nil {
			notes = append(notes, ghfail.StaleNote("github("+owners[i]+")", last.Err(), host, ghcache.AsOf(res.fresh.FetchedAt, time.Now())))
		}
		repos = append(repos, res.repos...)
	}
	if failed > 0 && failed == len(owners) {
		slog.Warn("Every GitHub owner query failed.", "owners", len(owners))
		return nil, notes, fresh, errors.New("github: every owner query failed")
	}
	slog.Info("Successfully fetched GitHub repos across owners.", "owners", len(owners), "failed", failed, "count", len(repos))
	return repos, notes, fresh, nil
}

// githubListOrg returns structured records for every repo owned by org (any
// GitHub user or org login) via `gh repo list --json`. Archived repos are
// included — the inventory is a finder, and you may still want to open an
// archived project. Returns the command error on failure so callers can note
// the degraded owner; a JSON parse failure is treated the same way.
//
// org is revalidated here, immediately before argv construction, rather than
// trusted from the caller: this is the last point before a config value, a
// discovered login, or a `clone --org` argument becomes a subprocess argument.
// The call is host-pinned, so an ambient GH_HOST cannot silently redirect the
// listing at a GitHub Enterprise instance and have its repos stamped
// Host: "github".
func githubListOrg(ctx context.Context, run exec.Runner, org, host string) ([]Repo, error) {
	repos, _, err := cachedListOrg(ctx, run, nil, false, org, host)
	return repos, err
}

// cachedListOrg is githubListOrg read through cache, with how old the listing
// is.
func cachedListOrg(ctx context.Context, run exec.Runner, cache *ghcache.Cache, refresh bool, org, host string) (repos []Repo, fresh ghcache.Freshness, err error) {
	if !githubauth.ValidOwner(org) {
		// Deliberately value-free: this string can reach a terminal, and org
		// is exactly the untrusted value that failed validation.
		return nil, fresh, errors.New("GitHub owner is outside the allowed owner charset")
	}
	slog.Debug("Preparing to fetch GitHub repos.", "owner", org)
	type row struct {
		Name      string `json:"name"`
		SSHURL    string `json:"sshUrl"`
		IsPrivate bool   `json:"isPrivate"`
	}
	var raw []row
	parse := func(out string) error {
		raw = nil
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return fmt.Errorf("%w: %w", errRepoListJSON, err)
		}
		return nil
	}
	out, fresh, err := cache.Read(ctx, githubauth.Runner(run, host), ghcache.Query{
		Kind: ghcache.KindRepoList, Host: host,
		Args: []string{"repo", "list", org, "--limit", "1000", "--json", "name,sshUrl,isPrivate"},
		TTL:  ghcache.RepoListTTL, Refresh: refresh, Validate: parse,
	})
	if errors.Is(err, errRepoListJSON) {
		slog.Error("Failed to parse GitHub JSON.", "owner", org, "error", err)
		return nil, fresh, err
	}
	if err != nil {
		slog.Error("Failed to fetch GitHub repos.", "owner", org, "error", err)
		// Categorical (#658): err is an *exec.CommandError whose text is gh's
		// stderr, which the configured host chooses. The cause stays on the
		// chain for errors.Is and in the log line above.
		return nil, fresh, termsafe.Categorical("gh repo list failed", err)
	}

	// Parsed again from what is being returned: Validate can have run on more
	// than one candidate.
	if err := parse(out); err != nil {
		return nil, fresh, err
	}

	repos = make([]Repo, 0, len(raw))
	for _, r := range raw {
		// r.Name is server-supplied and becomes a directory. Drop rather than
		// repair: a name we cannot file is a row we cannot act on. A leading
		// dot is filed under a "dot-" leaf (repoDirLeaf, #1057), so ".github"
		// is kept. Categorical log — the rejected value is exactly the
		// untrusted one.
		if _, ok := repoDirLeaf(r.Name); !ok {
			slog.Warn("Dropped a GitHub repo whose name is not a safe path segment.", "owner", org)
			continue
		}
		repos = append(repos, Repo{
			Host:    host,
			Owner:   org,
			Name:    r.Name,
			SSHURL:  r.SSHURL,
			Private: r.IsPrivate,
		})
	}
	slog.Info("Successfully fetched GitHub repos.", "owner", org, "count", len(repos))
	return repos, fresh, nil
}

// errRepoListJSON is a repo list gh answered but that does not decode.
var errRepoListJSON = errors.New("parsing gh repo list JSON")

// cloneRepo runs `gh repo clone name dest` and returns an error on failure. It
// keeps gh's credential handling for github.com clones (vs. a bare git clone).
//
// The call is host-pinned, and the pin is applied HERE rather than left to the
// call site: a clone's result persists to disk at Dir/github/<owner>/<name>, so
// an ambient GH_HOST redirecting it at an enterprise instance does not merely
// mislabel a table row — it leaves a checkout that originMatches then disagrees
// with on every later run. Taking exec.Runner (not a bare Run-only interface)
// is what lets the wrap live in here, where no future caller can forget it.
//
// gh runs `git clone` itself, outside internal/gitenv, so gh's environment
// loses what gitenv's Transport profile removes (#978): an exported
// GIT_WORK_TREE or GIT_INDEX_FILE, which git clone honours, would otherwise
// put the checkout or its index somewhere other than dest. core.fsmonitor is
// not pinned off here as Transport pins it: gh forwards arguments after `--`
// to `git clone`, whose -c writes them into the new repository's config.
func cloneRepo(ctx context.Context, run exec.Runner, name, dest, host string) error {
	slog.Debug("Preparing to clone from GitHub.", "repo", name, "dest", dest)
	_, err := githubauth.Runner(run, host).RunWithEnvFiltered(ctx, nil, gitenv.Unset(gitenv.Transport, os.Environ()), "gh", "repo", "clone", name, dest)
	if err != nil {
		slog.Error("Failed to clone from GitHub.", "repo", name, "dest", dest, "error", err)
		// Categorical (#658): gh's stderr is host-chosen text. The caller
		// already names the repo it was cloning.
		return termsafe.Categorical("gh repo clone failed", err)
	}
	slog.Info("Successfully cloned from GitHub.", "repo", name, "dest", dest)
	return nil
}

// cloneBareRepo runs `gh repo clone name dest -- --bare`, forwarding --bare to
// the underlying git clone (gh passes post-`--` args straight through). It keeps
// gh's credential handling for github.com, same as cloneRepo — the worktree
// layout's bare-clone step — and the same in-function host pin, for the same
// reason: a bare clone persists to disk too. It scrubs gh's environment as
// cloneRepo does, for the same reason.
func cloneBareRepo(ctx context.Context, run exec.Runner, name, dest, host string) error {
	slog.Debug("Preparing to bare-clone from GitHub.", "repo", name, "dest", dest)
	_, err := githubauth.Runner(run, host).RunWithEnvFiltered(ctx, nil, gitenv.Unset(gitenv.Transport, os.Environ()), "gh", "repo", "clone", name, dest, "--", "--bare")
	if err != nil {
		slog.Error("Failed to bare-clone from GitHub.", "repo", name, "dest", dest, "error", err)
		// Categorical (#658), as cloneRepo.
		return termsafe.Categorical("gh repo clone --bare failed", err)
	}
	slog.Info("Successfully bare-cloned from GitHub.", "repo", name, "dest", dest)
	return nil
}

// ownersNote is the note for a failed owner resolution. Only a failed login
// lookup ran gh; anything else is the configured owner list being refused
// before any query, which config.toml fixes and doctor does not check.
func ownersNote(err error, host string) string {
	if errors.Is(err, githubauth.ErrLoginUnavailable) {
		return ghfail.Note("github owners", err, host)
	}
	return "github owners: configured owners refused (fix the owners list in config.toml)"
}
