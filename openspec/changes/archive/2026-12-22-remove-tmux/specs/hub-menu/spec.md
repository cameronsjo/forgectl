## MODIFIED Requirements

### Requirement: Hub layout
On a terminal, bare `forgectl` SHALL open the hub: a status line, then the pinned commands (`pr`, `projects`, `sessions`) in that order, then up to three recent commands ranked by shell history, then one row per area (`agents`, `repos`, `shell`, `setup`). When no `config.toml` exists, a `forgectl init` row MUST show first.

#### Scenario: First run
- **WHEN** bare `forgectl` opens on a terminal with no `config.toml`
- **THEN** a `forgectl init` row is shown above the pinned commands

### Requirement: Numbered keys never run a command
Keys `1` to `9` SHALL open the pinned rows and then the areas, in order. A keyed row MUST only open a list or the argument picker and MUST NOT run a command. Recent rows and the first-run `init` row MUST carry no key, so a key always means the same row.

#### Scenario: Press 1 on the hub
- **WHEN** the operator presses `1` on the top hub screen
- **THEN** the `pr` row opens its subcommands and nothing runs

#### Scenario: Digits inside an area
- **WHEN** the operator presses `3` inside an area
- **THEN** the cursor moves to the third row and only `enter` acts on it

## REMOVED Requirements

### Requirement: menu reads only local sources
**Reason**: Its tmux session count is gone, and with it the only scenario it had.
**Migration**: Drop `header.tmux_sessions` from scripts that read `menu --json`; `tmux list-sessions` gives the same count.

## ADDED Requirements

### Requirement: menu reads only git files and the review store
The status line SHALL come from the checkout's `.git` files and the PR review store, both read locally under the hub's short time budget. `menu` MUST NOT use the network, and the review store MUST be read only when it already exists.

#### Scenario: No review store yet
- **WHEN** no review was ever started, so there is no review store
- **THEN** `menu --json` reports `header.reviews` as `null`, never a zero count, and no store is created
