## MODIFIED Requirements

### Requirement: Repository containment
`env set`, `env get` and `env redact` MUST run inside a git repository, exiting 1 outside one, and MUST refuse a `--file` that resolves outside it, symlink escapes included. `env keys` and `env check` print names only, so they SHALL read a file at any path. Every verb SHALL pin the resolved directory so a path swap cannot redirect a later read or write.

#### Scenario: Outside a repository
- **WHEN** `forgectl env set KEY` runs outside any git work tree
- **THEN** it exits 1 and tells the operator to `cd` into the repository

#### Scenario: Symlink escaping the repo
- **WHEN** `env set`, `env get` or `env redact` gets a `--file` naming a symlink that resolves outside the repository
- **THEN** the command refuses

#### Scenario: Key names of a file outside a checkout
- **WHEN** `forgectl env keys --file /tmp/x/.env` runs, from inside or outside a git work tree
- **THEN** it prints the file's key names and no value
