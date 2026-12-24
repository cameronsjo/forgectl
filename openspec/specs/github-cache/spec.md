# github-cache Specification

## Purpose
forgectl processes share recent GitHub results on disk, so a list several of them show is fetched once, and a failed fetch leaves the last good list in place with its age and the cause.

## Requirements

### Requirement: Shared results for displayed lists
`pr dash`, `status` and `projects list` SHALL reuse a GitHub result another forgectl process saved: pull-request searches for up to one minute and repository lists for up to five, unless `[github_cache]` sets other lifetimes. `--refresh` on each SHALL ask GitHub and save the answer.

#### Scenario: Two dashboards
- **WHEN** `pr dash` runs twice within a minute
- **THEN** the second run makes no GitHub search

#### Scenario: Refresh
- **WHEN** `pr dash --refresh` runs within a minute of another `pr dash`
- **THEN** it searches GitHub and saves the new result

### Requirement: Reads that are acted on are never cached
A read that decides a review, a clone, a prune or a merge MUST ask GitHub every time. This covers `pr <ref>`, `pr pick`, `pr prs`, `pr reviewed sync`, `projects pick`, `projects clone`, `projects worktree` and `sweep`.

#### Scenario: Picking after a dashboard
- **WHEN** `pr pick` runs just after `pr dash`
- **THEN** its rows come from new GitHub searches

### Requirement: One process refetches
When a saved result is stale, one process SHALL refetch it while others show the stale result marked stale. A process with no result to show SHALL wait for the one that is asking and use its answer or its failure. So SHALL `--refresh`, and `projects list --json` without `--limit`, whose bare array cannot say its rows are stale. When that wait runs out, the earlier rows SHALL be shown with a note giving the cause and their age.

#### Scenario: Two panes at once
- **WHEN** a saved result is stale and two processes read it together
- **THEN** one asks GitHub and the other shows the earlier rows as stale

#### Scenario: Bare array while another process refetches
- **WHEN** the saved repository list is stale, another process is refetching it, and `projects list --json --strict` runs
- **THEN** it prints the new rows once that process finishes, or, when the wait runs out, the earlier rows with a note on stderr and exit 1

### Requirement: A failed read keeps the last good result
When a fetch fails, forgectl SHALL keep showing the last good result, mark it stale, and add a note with the cause and the result's age. With no earlier result the read SHALL be reported as failed, never as an empty list. `pr dash` MUST still exit 1 when both of its queries failed. A rate-limited read SHALL NOT be retried for one minute unless `--refresh` is given.

#### Scenario: GitHub unreachable after an earlier read
- **WHEN** GitHub is unreachable and `status` has an earlier `prs` result
- **THEN** the section is `degraded`, keeps the earlier rows, and a note says GitHub could not be reached and when the rows were fetched

#### Scenario: GitHub unreachable on the first read
- **WHEN** GitHub is unreachable and nothing was saved
- **THEN** the note says the query failed and no count of 0 is shown

### Requirement: Age and last error are visible
Text views SHALL say `as of HH:MM`, with the date when it was not today, and add `stale` for a stale result. JSON SHALL carry `fetched_at`, `stale` and `last_error` (`cause`, `message`, `at`) for each GitHub-backed list: under `freshness` in `pr dash --json` and `status --json`'s `prs.data`, and under `github` in `projects list --json --limit N`.

#### Scenario: Rate limited
- **WHEN** the last search was rate limited and earlier rows are shown
- **THEN** `last_error.cause` is `rate_limited`, `stale` is true and `fetched_at` is the earlier fetch

### Requirement: Private files that hold no credential
Entries SHALL be under `$XDG_CACHE_HOME/forgectl/gh/` (`~/.cache/forgectl/gh/` when unset or relative), readable by the user only. They MUST NOT hold a token, a value derived from one, or gh's error output. Entries SHALL be separate for each host and stored gh login, and reads of github.com MUST skip the cache when `GH_TOKEN` or `GITHUB_TOKEN` is set.

#### Scenario: Switching accounts
- **WHEN** the operator runs `gh auth switch` and then `pr dash`
- **THEN** no row saved for the first account is shown

#### Scenario: Token in the environment
- **WHEN** `GH_TOKEN` is set and `pr dash` runs twice
- **THEN** both runs search GitHub and nothing is saved

### Requirement: The cache is optional
When the directory, a lock or an entry cannot be used, the verb SHALL ask GitHub directly and MUST NOT fail for that reason.

#### Scenario: Unwritable cache directory
- **WHEN** the cache directory cannot be created
- **THEN** `pr dash` shows GitHub's answer as if there were no cache

### Requirement: Configurable lifetimes
`[github_cache] pr_ttl_seconds` SHALL set how long pull-request searches are reused and `repo_ttl_seconds` how long repository lists are. Each unset key SHALL keep its default. A set value MUST be from 1 to 86400; any other, 0 included, MUST be refused when the file loads, naming the key. The process reading a saved result SHALL judge its age by its own configuration.

#### Scenario: Longer pull-request lifetime
- **WHEN** `pr_ttl_seconds = 600` is set and `pr dash` runs five minutes after another `pr dash`
- **THEN** it makes no GitHub search and its rows are not marked stale

#### Scenario: Lifetime shorter than a GitHub call
- **WHEN** `pr_ttl_seconds = 1` is set, nothing is saved, and two `pr dash` runs overlap on searches that take two seconds
- **THEN** the second uses the first's answers and searches nothing itself

#### Scenario: One key set
- **WHEN** only `repo_ttl_seconds` is set
- **THEN** pull-request searches are still reused for one minute

#### Scenario: Refused value
- **WHEN** `pr_ttl_seconds = 0` is set and `pr dash` runs
- **THEN** it exits 2 naming `github_cache.pr_ttl_seconds`
- **AND** `forgectl config` runs and marks that key refused
