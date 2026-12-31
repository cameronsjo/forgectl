package config

import (
	"fmt"
	"time"
)

// GhCacheConfig is the [github_cache] section: how long forgectl reuses a
// GitHub result another forgectl process saved (docs/github-cache.md). It is
// not part of [github], which is pinned to the host alone.
//
// The keys are pointers so an explicit 0 can be refused: it could mean either
// "the default" or "never reuse".
type GhCacheConfig struct {
	// PrTTLSeconds is for pull-request searches. Unset means 60.
	PrTTLSeconds *int `toml:"pr_ttl_seconds"`
	// RepoTTLSeconds is for an owner's repository list. Unset means 300.
	RepoTTLSeconds *int `toml:"repo_ttl_seconds"`
}

// githubCacheMaxTTLSeconds caps a lifetime at a day. A larger value is more
// likely a unit mistake than a wish for older rows.
const githubCacheMaxTTLSeconds = 24 * 60 * 60

// IsZero reports whether the [github_cache] section was absent or empty.
func (gc GhCacheConfig) IsZero() bool {
	return gc.PrTTLSeconds == nil && gc.RepoTTLSeconds == nil
}

// PrTTL is how long a pull-request search is reused, 0 when unset.
func (gc GhCacheConfig) PrTTL() time.Duration { return ttlSeconds(gc.PrTTLSeconds) }

// RepoTTL is how long a repository list is reused, 0 when unset.
func (gc GhCacheConfig) RepoTTL() time.Duration { return ttlSeconds(gc.RepoTTLSeconds) }

func ttlSeconds(n *int) time.Duration {
	if n == nil {
		return 0
	}
	return time.Duration(*n) * time.Second
}

// validate returns the dotted keys whose value is refused, and an error about
// the first.
func (gc GhCacheConfig) validate() (refused []string, err error) {
	for _, k := range []struct {
		name  string
		value *int
	}{
		{"github_cache.pr_ttl_seconds", gc.PrTTLSeconds},
		{"github_cache.repo_ttl_seconds", gc.RepoTTLSeconds},
	} {
		if k.value == nil || (*k.value >= 1 && *k.value <= githubCacheMaxTTLSeconds) {
			continue
		}
		refused = append(refused, k.name)
		if err == nil {
			err = invalidValueError{message: fmt.Sprintf(
				"%s = %d: must be from 1 to %d; leave it out for the default",
				k.name, *k.value, githubCacheMaxTTLSeconds)}
		}
	}
	return refused, err
}
