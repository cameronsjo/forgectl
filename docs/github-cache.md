# The shared GitHub cache

Several forgectl processes often ask GitHub the same question: two cockpits, a `pr dash`, a pane that runs `status --json` every few seconds. They share the answers through files on disk, so each question is asked once.

## What reads through it

| Read | Verbs | Reused for |
| --- | --- | --- |
| PRs awaiting your review, and your open PRs | `pr dash`, `status`, `status --tui` | 1 minute |
| An owner's repositories | `projects list` | 5 minutes |
| Your login, when `[projects] owners` is unset | `projects list` | 24 hours |

The first two times can be changed in `config.toml`:

```toml
[github_cache]
pr_ttl_seconds   = 60   # pull-request searches
repo_ttl_seconds = 300  # an owner's repositories
```

Each is from 1 to 86400 seconds, and a key left out keeps its default. Any other value, 0 included, makes the file invalid: commands exit 2 and name the key. A longer time also means that rows are called stale later, and that plain `projects list --json` can be that much older.

`--refresh` on `pr dash`, `status` and `projects list` asks GitHub now and saves the answer for the others. In the cockpit, `r` and `R` do the same.

**Everything else asks GitHub every time**, most of it because it acts on what it reads:

- `pr <ref>`, `pr pick`, `pr prs` and `pr reviewed sync`. These choose what to review, or prune review marks.
- `projects pick`, `clone` and `worktree`. These clone the row you choose.
- `sweep`. Its ledger says which PRs are marker-clean, and a merge can follow from that.
- Every other GitHub read, such as `review`, `events` and `surface close`.

## What you see

- **Text views** say `as of 14:02`, with the date when it was not today, and add `stale` when the result is past its time or the last attempt to replace it failed.
- **A failed read keeps the last good result.** The rows stay, and a note gives the cause and the age: `your-open: refresh failed (github.com rate limit reached; retry in a few minutes); showing data as of 14:02`. With no earlier result, the note is `query failed (…)`, and `status` says `awaiting you not loaded` rather than 0. Either way `projects list --strict` and `status --strict` exit 1, and `pr dash` exits 1 when both of its queries failed.
- **JSON** carries one object per GitHub-backed list:

  ```json
  {"fetched_at": "2026-12-23T14:02:11Z", "stale": true,
   "last_error": {"cause": "rate_limited", "message": "github.com rate limit reached; retry in a few minutes", "at": "2026-12-23T14:09:40Z"}}
  ```

  `fetched_at` is null when there is no result (`stale` is then true), and `last_error` is null when the last attempt succeeded. `cause` is one of `gh_missing`, `timeout`, `canceled`, `not_signed_in`, `token_rejected`, `rate_limited`, `unreachable` or `other`.

  | Document | Where |
  | --- | --- |
  | `pr dash --json` | `freshness.awaiting_you`, `freshness.your_open` |
  | `status --json` | the same, under `prs.data` |
  | `projects list --json --limit N` | `github` |

  Plain `projects list --json` is a bare array with no room for it. So it never prints stale rows without a note on stderr, which `--strict` turns into exit 1. Pass `--limit 0` for every row plus `github`.

## How it behaves

- **One process asks.** A process that finds a stale result takes that entry's lock and asks. The others show the stale result at once, marked stale. With nothing to show yet, they wait for the one that is asking and use its answer. Plain `projects list --json` and `--refresh` wait too. If the wait runs out, they show the earlier result with a `refresh failed (…)` note.
- **A rate-limited read is not retried for a minute**, unless you pass `--refresh`. Any other failure is retried on the next run.
- **A hung GitHub does not hide an earlier result.** When there is one, a refetch, or a wait for another process's, gives up after 30 seconds, or after three quarters of the caller's `--timeout` if that is sooner.
- **It is optional.** If the directory cannot be used, forgectl asks GitHub directly.

## The files

Entries are in `$XDG_CACHE_HOME/forgectl/gh/`, or `~/.cache/forgectl/gh/` when that is unset or relative. The directory is `0700` and the files `0600`. They hold what the list shows (PR titles, repository names and clone URLs, private ones included), the fetch time, and a failure's cause and time. They never hold a token or anything gh wrote to stderr. Deleting the directory is safe.

Entries are separate for each GitHub host and for each login gh has stored for it, so `gh auth switch` never shows one account's rows to another. A result is not saved if the login changed while gh was running. **When `GH_TOKEN` or `GITHUB_TOKEN` is set, reads of github.com skip the cache**: the token picks the account, and forgectl does not write anything derived from a token to disk.

Refetches are full requests. GitHub sends no `ETag` on search results, and `gh repo list` is a GraphQL call, so there is no conditional request to make.
