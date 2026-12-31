package githubauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/ghfail"
	"github.com/cameronsjo/forgectl/internal/pr"
)

// MaxOwners caps how many distinct owners one operation may enumerate. The
// owner set comes from low-trust config, and each owner becomes at least one
// subprocess, so the count is bounded before any of them is spawned.
const MaxOwners = 64

// MaxOwnerBytes caps a single owner value's length. GitHub logins are far
// shorter; the bound exists so a hostile config value cannot become an
// oversized argv component.
const MaxOwnerBytes = 256

// ErrLoginUnavailable is the safe sentinel returned when the authenticated
// GitHub.com login cannot be established — no auth, malformed output, a
// rejected value, or a cancelled discovery call. Callers match it with
// errors.Is; the raw subprocess cause never rides along, because gh stderr can
// carry tokens and terminal control sequences.
var ErrLoginUnavailable = errors.New("authenticated GitHub login unavailable")

// errUnusableLogin is discoverLogin's refusal of gh's answer.
var errUnusableLogin = errors.New("gh returned an unusable login value")

// ValidOwner reports whether owner is usable as a `gh` argv owner component.
// It delegates to pr.ValidOwnerRepoPart — the repo's one anchored owner
// predicate (charset plus the leading-'-' and ".." guards) — deliberately
// rather than growing a second regex that could drift from it at an argv
// boundary.
func ValidOwner(owner string) bool { return pr.ValidOwnerRepoPart(owner) }

// ErrViewerLoginInvalid reports a GraphQL viewer response that succeeded at the
// subprocess layer but did not return a valid GitHub account login.
var ErrViewerLoginInvalid = errors.New("gh returned an unusable viewer login")

const (
	viewerLoginQuery    = "query { viewer { login } }"
	maxViewerLoginBytes = 64
	maxViewerRespBytes  = 64 << 10
)

// ValidViewerLogin reports whether login is a valid GitHub or Enterprise
// Managed User login (1–64 ASCII letters, digits, hyphens, or underscores, not
// starting with '-').
func ValidViewerLogin(login string) bool {
	if login == "" || len(login) > maxViewerLoginBytes || login[0] == '-' {
		return false
	}
	for i := 0; i < len(login); i++ {
		c := login[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// ViewerLogin resolves the authenticated `viewer { login }` over GraphQL using
// a host-pinned, token-scrubbed `gh api graphql --hostname <host>` call.
func ViewerLogin(ctx context.Context, run exec.Runner, host string) (string, error) {
	gh, pinnedHost := EnsurePinned(run, host)
	out, err := gh.Run(ctx, "gh", GraphQLArgs(pinnedHost, "-f", "query="+viewerLoginQuery)...)
	if err != nil {
		if SafeContextSentinel(err) {
			return "", errors.Join(ErrLoginUnavailable, err)
		}
		return "", fmt.Errorf("%w: gh api graphql (viewer): %w", ErrLoginUnavailable, ghfail.Categorize(err))
	}
	var resp struct {
		Data struct {
			Viewer struct {
				Login string `json:"login"`
			} `json:"viewer"`
		} `json:"data"`
	}
	if len(out) > maxViewerRespBytes || json.Unmarshal([]byte(out), &resp) != nil || !ValidViewerLogin(resp.Data.Viewer.Login) {
		return "", fmt.Errorf("%w: %w", ErrLoginUnavailable, ErrViewerLoginInvalid)
	}
	return resp.Data.Viewer.Login, nil
}

// ResolveOwners returns the owner set an operation should enumerate.
//
// A non-empty configured list is authoritative and makes zero discovery calls.
// An absent or explicitly empty list resolves the authenticated login on the
// configured host exactly once, through the pinned Runner so an ambient
// GH_HOST cannot redirect the question at a host nobody chose.
//
// Every value — configured or discovered — passes the same validation and
// byte budget, and the whole set is deduplicated case-insensitively (GitHub
// logins are case-insensitive; the first spelling and input order are kept)
// and count-bounded before it is returned. A refusal returns no owners at all:
// a bad later element must not leave earlier elements queryable.
func ResolveOwners(ctx context.Context, run exec.Runner, configured []string, host string) ([]string, error) {
	return ResolveOwnersCached(ctx, run, nil, false, configured, host)
}

// ResolveOwnersCached is ResolveOwners with login discovery read through
// cache, for an inventory that is only displayed. A nil cache asks GitHub, and
// refresh asks it even when the cached login is fresh.
func ResolveOwnersCached(ctx context.Context, run exec.Runner, cache *ghcache.Cache, refresh bool, configured []string, host string) ([]string, error) {
	if len(configured) == 0 {
		login, err := discoverLogin(ctx, run, cache, refresh, host)
		if err != nil {
			return nil, err
		}
		return []string{login}, nil
	}
	return normalizeOwners(configured)
}

// discoverLogin asks the configured GitHub host who the operator is, through
// the pinned runner, and validates the answer as hostile input. Wrapping here
// is safe even when run is already pinned: the double wrap is idempotent for
// the same host.
func discoverLogin(ctx context.Context, run exec.Runner, cache *ghcache.Cache, refresh bool, host string) (string, error) {
	out, _, err := cache.Read(ctx, Runner(run, host), ghcache.Query{
		Kind: "login", Host: host, Args: []string{"api", "user", "--jq", ".login"},
		TTL: ghcache.LoginTTL, Refresh: refresh,
		Validate: func(out string) error {
			if _, ok := parseLogin(out); !ok {
				return errUnusableLogin
			}
			return nil
		},
	})
	if errors.Is(err, errUnusableLogin) {
		return "", fmt.Errorf("%w: %w", ErrLoginUnavailable, err)
	}
	if err != nil {
		// The pinned runner has already reduced a cancellation or expired
		// deadline to a bare standard sentinel; join it so callers keep both
		// identities. Anything else is a raw cause and is dropped entirely.
		if SafeContextSentinel(err) {
			return "", errors.Join(ErrLoginUnavailable, err)
		}
		// ghfail.Categorize keeps only the cause's category, so a note can
		// still say why (forgectl#1148) without carrying gh's text.
		return "", fmt.Errorf("%w: gh could not report the authenticated login: %w", ErrLoginUnavailable, ghfail.Categorize(err))
	}
	login, _ := parseLogin(out) // Validate has accepted it
	return login, nil
}

// parseLogin validates one login out of POST-Runner output.
//
// The input is what exec.OSRunner.Run already returned, which has had every
// trailing LF stripped — so a surviving "\n" means gh emitted more than one
// record, and a single trailing "\r" is the residue of one stripped CRLF. No
// claim is made about how many terminal bare LFs the child wrote: production
// cannot observe that, so neither can a test.
func parseLogin(out string) (string, bool) {
	if strings.Contains(out, "\n") {
		return "", false
	}
	login := strings.TrimSuffix(out, "\r")
	if strings.Contains(login, "\r") {
		return "", false
	}
	if login == "" || len(login) > MaxOwnerBytes || !ValidOwner(login) {
		return "", false
	}
	return login, true
}

// normalizeOwners validates, deduplicates, and bounds a configured owner list.
// Every value is checked before anything is returned, so a malformed element
// anywhere in the list means zero owner queries rather than a partial scope.
func normalizeOwners(configured []string) ([]string, error) {
	owners := make([]string, 0, len(configured))
	seen := make(map[string]struct{}, len(configured))
	for i, owner := range configured {
		if len(owner) > MaxOwnerBytes {
			return nil, fmt.Errorf("configured owner %d is longer than %d bytes", i+1, MaxOwnerBytes)
		}
		if !ValidOwner(owner) {
			return nil, fmt.Errorf("configured owner %d is outside the allowed owner charset", i+1)
		}
		key := strings.ToLower(owner)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		owners = append(owners, owner)
	}
	if len(owners) > MaxOwners {
		return nil, fmt.Errorf("configured owners resolve to %d distinct accounts, more than the %d allowed", len(owners), MaxOwners)
	}
	return owners, nil
}
