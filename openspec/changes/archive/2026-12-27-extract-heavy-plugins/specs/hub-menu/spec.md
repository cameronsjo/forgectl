## MODIFIED Requirements

### Requirement: Hub layout
On a terminal, bare `forgectl` SHALL open the hub: a status line, then the pinned commands (`pr`, `projects`) in that order, then up to three recent commands ranked by shell history, then one row per area (`agents`, `repos`, `shell`, `setup`). When no `config.toml` exists, a `forgectl init` row MUST show first.

#### Scenario: First run
- **WHEN** bare `forgectl` opens on a terminal with no `config.toml`
- **THEN** a `forgectl init` row is shown above the pinned commands
