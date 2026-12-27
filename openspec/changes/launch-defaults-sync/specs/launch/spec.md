## ADDED Requirements

### Requirement: Syncing launch defaults

When `[launch] defaults_source` is set, forgectl SHALL also write the `[launch.defaults]` / `[launch.defaults.<harness>]` field that `launch default set` edits to that file. When `[launch] defaults_sync` is also true, it SHALL commit only that file and push it, never staging another path and never force-pushing, and SHALL report a failed or rejected push without losing the local commit. With `defaults_source` unset it SHALL behave exactly as before.

#### Scenario: Mirror the shared default to the source

- **WHEN** `[launch] defaults_source` points at a file and the operator runs `forgectl launch default set effort high`
- **THEN** that file gains `effort = "high"` under `[launch.defaults]`, in addition to `config.toml`, creating the file and its parent directory if absent

#### Scenario: Commit and push when sync is on

- **WHEN** `[launch] defaults_sync` is true, the source is in a git repository, and the set changed it
- **THEN** forgectl commits only the defaults file, pushes it, and reports that the other machines pick it up on their next apply

#### Scenario: Only the defaults file is committed

- **WHEN** another tracked file has an uncommitted change and a sync runs
- **THEN** that change is not included in forgectl's commit

#### Scenario: A rejected push keeps the commit local

- **WHEN** the push is rejected because the branch moved or pushes to it are restricted
- **THEN** the command reports the failure, says to push it manually, and the commit remains in the local repository

#### Scenario: Nothing to push when already in sync

- **WHEN** `defaults_sync` is true but the source already matches the new value
- **THEN** nothing is committed or pushed and the command says so

#### Scenario: Unset source is unchanged behavior

- **WHEN** `[launch] defaults_source` is empty and the operator runs `forgectl launch default set effort high`
- **THEN** only `config.toml` changes and the command prints the per-machine note

### Requirement: Reading synced launch defaults

When `[launch] defaults_source` is set, forgectl SHALL fill any unset `[launch.defaults]` / `[launch.defaults.<harness>]` field from that file when it resolves a launch, so a value another machine set and pushed reaches this machine through the dotfiles pull, with no config.toml rewrite. This machine's own config.toml SHALL win over the file. A missing file SHALL change nothing; an unreadable or unparseable one SHALL warn and change nothing, so a launch never depends on the file.

#### Scenario: A value only in the synced file is used

- **WHEN** `defaults_source` names a file with `[launch.defaults] effort = "high"` and this machine's config sets no effort
- **THEN** the resolved effort is `high`

#### Scenario: This machine's own value wins

- **WHEN** the synced file sets `effort = "high"` and this machine's config sets `effort = "low"`
- **THEN** the resolved effort is `low`

#### Scenario: A missing or broken synced file is ignored

- **WHEN** `defaults_source` names a file that does not exist or does not parse
- **THEN** the launch resolves from this machine's config alone, and a broken file is reported with a warning

