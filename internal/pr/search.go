package pr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghcache"
)

// DefaultSearchLimit is the --limit every @me-scoped `gh search prs` query
// passes when SearchOpts.Limit is zero. gh's own default is 30, which silently
// truncated `pr prs`/`pr dash` whenever a query exceeded it — the limit is now
// always explicit, and hitting it surfaces as a truncation note, never a
// silent cap.
const DefaultSearchLimit = 200

// SearchOpts scopes one `gh search prs` query. Exactly one of WhoFlag or Owner
// must be set: WhoFlag is the @me-involvement scoping `pr prs`/`pr dash` use
// (--author / --assignee / --review-requested), Owner is the owner-wide
// inventory scoping `forgectl review` uses.
type SearchOpts struct {
	WhoFlag string // one of the three allowlisted @me flags
	Owner   string // --owner value; validated against the anchored charset
	Limit   int    // rows per query; 0 → DefaultSearchLimit
}

// searchWhoFlags is the exact allowlist of @me scoping flags. SearchOpts input
// can originate from config, so the flag is matched deny-by-default rather
// than passed through to the argv.
var searchWhoFlags = map[string]bool{
	"--author":           true,
	"--assignee":         true,
	"--review-requested": true,
}

// SearchPRs runs one open-PR `gh search prs` query over run and parses the
// rows. It is the ONE search path both surfaces share: pr prs/dash call it
// with WhoFlag, internal/review's GitHub source calls it with Owner. truncated
// reports that the row count hit the (always explicit) --limit, so the caller
// can degrade to a note instead of silently under-reporting.
//
// It always asks GitHub. A view that is only displayed can use
// cachedSearchPRs.
func SearchPRs(ctx context.Context, run exec.Runner, opts SearchOpts) (prs []PR, truncated bool, err error) {
	prs, truncated, _, err = cachedSearchPRs(ctx, run, nil, "", false, opts)
	return prs, truncated, err
}

// cachedSearchPRs is SearchPRs read through cache, with how old the rows are.
// run must be pinned to host. A nil cache asks GitHub; refresh asks it even
// when the cached rows are fresh.
func cachedSearchPRs(ctx context.Context, run exec.Runner, cache *ghcache.Cache, host string, refresh bool, opts SearchOpts) (prs []PR, truncated bool, fresh ghcache.Freshness, err error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}

	args := []string{"search", "prs"}
	switch {
	case opts.WhoFlag != "" && opts.Owner != "":
		return nil, false, fresh, fmt.Errorf("SearchOpts: WhoFlag and Owner are mutually exclusive")
	case opts.WhoFlag != "":
		if !searchWhoFlags[opts.WhoFlag] {
			return nil, false, fresh, errors.New("SearchOpts: unsupported who-flag")
		}
		args = append(args, opts.WhoFlag, "@me")
	case opts.Owner != "":
		// Owner can come from config — low-trust input headed for an argv.
		if !ValidOwnerRepoPart(opts.Owner) {
			// Categorical (#562): the value is never echoed.
			return nil, false, fresh, errors.New("SearchOpts: owner outside allowed charset")
		}
		args = append(args, "--owner", opts.Owner)
	default:
		return nil, false, fresh, fmt.Errorf("SearchOpts: one of WhoFlag or Owner is required")
	}
	args = append(args, "--state", "open", "--json", prSearchFields, "--limit", strconv.Itoa(limit))

	out, fresh, err := cache.Read(ctx, run, ghcache.Query{
		Kind: ghcache.KindPullRequests, Host: host, Args: args, TTL: ghcache.PullRequestTTL, Refresh: refresh,
		Validate: validSearchOutput,
	})
	if err != nil {
		return nil, false, fresh, err
	}
	prs, rawCount, err := parseSearchPRs(out)
	if err != nil {
		return nil, false, fresh, err
	}
	// Truncation is judged on the RAW response size, not the filtered length:
	// a hostile row skipped out of an exactly-full response must still read as
	// a capped query, or the sentinel goes silent right when the inventory is
	// big enough to matter.
	return prs, rawCount >= limit, fresh, nil
}

// validSearchOutput accepts what parseSearchPRs can decode. It decodes only
// the JSON: a row parseSearchPRs would skip is still skipped, and logged,
// there.
func validSearchOutput(out string) error {
	if strings.TrimSpace(out) == "" {
		return nil
	}
	var raw []ghSearchPR
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return fmt.Errorf("parse gh search prs output: %w", err)
	}
	return nil
}
