## MODIFIED Requirements

### Requirement: Shared results for displayed lists
`pr dash`, `status` and `projects list` SHALL reuse a GitHub result another forgectl process saved: pull-request searches for up to one minute and repository lists for up to five, unless `[github_cache]` sets other lifetimes. `--refresh` on each SHALL ask GitHub and save the answer.

#### Scenario: Two dashboards
- **WHEN** `pr dash` runs twice within a minute
- **THEN** the second run makes no GitHub search

#### Scenario: Refresh
- **WHEN** `pr dash --refresh` runs within a minute of another `pr dash`
- **THEN** it searches GitHub and saves the new result

## ADDED Requirements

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
