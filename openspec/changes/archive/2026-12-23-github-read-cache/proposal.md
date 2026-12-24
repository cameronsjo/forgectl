## Why

Every forgectl process asks GitHub for the same lists on its own, and each spends the rate limit. When a read fails there is nothing to show and nothing says how old a list is (cameronsjo/forgectl#1299).

## What Changes

- `pr dash`, `status` (and its cockpit) and `projects list` share GitHub results on disk: PR searches for a minute, repository lists for five.
- New flag `--refresh` on those three verbs. In the cockpit, `r` and `R` also bypass a saved result.
- A failed read keeps the last good rows, marked stale, with a note naming the cause and their age.
- Text views say `as of HH:MM`. New JSON fields: `freshness` in `pr dash --json` and in `status --json`'s `prs.data`, and `github` in `projects list --json --limit N`.

Not included, and why:

- **Conditional requests.** GitHub sends no `ETag` on search results, and `gh repo list` is GraphQL.
- **`sweep`.** Its ledger marks PRs marker-clean, which a merge can rely on, so it always asks GitHub.
- **The drain's launch-time reads.** The drain is gone.
- **Lifetimes in `config.toml`.** Left to a follow-up.

## Impact

- New `internal/ghcache`; `internal/ghfail`, `internal/githubauth`, `internal/pr`, `internal/projects` and `internal/cli`.
- New files under `$XDG_CACHE_HOME/forgectl/gh/`.
- `docs/github-cache.md`, the `status` and `projects` command pages, and the README roster.
