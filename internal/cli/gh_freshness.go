package cli

import (
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/ghfail"
)

// refreshFlagUsage is --refresh on the verbs that read GitHub through the
// shared cache (docs/github-cache.md).
const refreshFlagUsage = "ask GitHub now instead of using a recent saved result"

// githubCache is the user's shared GitHub cache with the configured lifetimes.
func githubCache(cfg config.GhCacheConfig) *ghcache.Cache {
	return ghcache.Default().
		WithTTL(ghcache.KindPullRequests, cfg.PrTTL()).
		WithTTL(ghcache.KindRepoList, cfg.RepoTTL())
}

// ghFreshnessJSON says how old a GitHub-backed list is. All three keys are
// always present: fetched_at is null when there is no result at all, and
// last_error is null when the last fetch succeeded.
type ghFreshnessJSON struct {
	FetchedAt *time.Time       `json:"fetched_at"`
	Stale     bool             `json:"stale"`
	LastError *ghLastErrorJSON `json:"last_error"`
}

// ghLastErrorJSON is the last failed fetch. Cause is a ghfail code and Message
// its fixed text; gh's own words are never in either.
type ghLastErrorJSON struct {
	Cause   string    `json:"cause"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

func newGhFreshnessJSON(f ghcache.Freshness, host string) ghFreshnessJSON {
	j := ghFreshnessJSON{Stale: f.Stale}
	if !f.FetchedAt.IsZero() {
		at := f.FetchedAt.UTC().Truncate(time.Second)
		j.FetchedAt = &at
	}
	if e := f.LastError; e != nil {
		j.LastError = &ghLastErrorJSON{
			Cause:   e.Cause.Code(),
			Message: ghfail.Reason(e.Err(), host),
			At:      e.At.UTC().Truncate(time.Second),
		}
	}
	return j
}

// asOf is "as of 14:02" or "as of 14:02, stale" for a human view of the lists
// in all: the oldest fetch, stale if any is. It is "" when none has a result.
func asOf(all ...ghFreshnessJSON) string {
	var oldest *time.Time
	stale := false
	for _, f := range all {
		if f.FetchedAt != nil && (oldest == nil || f.FetchedAt.Before(*oldest)) {
			oldest = f.FetchedAt
		}
		stale = stale || f.Stale
	}
	if oldest == nil {
		return ""
	}
	s := "as of " + ghcache.AsOf(*oldest, time.Now())
	if stale {
		s += ", stale"
	}
	return s
}
