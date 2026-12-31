## MODIFIED Requirements

### Requirement: Explicit backend
`surface launch [target]` MUST require `--surface` naming `hc`, the only surface forgectl launches on; there is no default and no detection. A bare target name SHALL resolve beneath the projects root by exact match and an ambiguous name MUST be refused; a path may be anywhere. `--harness` overrides the profile's harness, and `--name` overrides the display name.

#### Scenario: Missing backend
- **WHEN** the user runs `forgectl surface launch .` without `--surface`
- **THEN** the launch is refused and no surface is created

#### Scenario: A removed surface name
- **WHEN** the user runs `forgectl surface launch . --surface tmux`
- **THEN** it is refused as an unknown surface name, the message says `hc` is the only surface, and nothing is created

#### Scenario: Ambiguous project name
- **WHEN** a bare target name matches more than one project
- **THEN** the launch is refused rather than guessing

### Requirement: hc worker verbs
The worker verbs (`list`, `read`, `ready`, `wait`, `brief`, `close`, `forget`, `tag`) SHALL take `--surface`, defaulting to `hc`, the only worker surface, and read hc's ledger; any other value MUST exit 2. Under hc, a ready verdict MUST need both hc's reported status (`idle` or `done`; `blocked` is blocked) and a screen showing the harness's input prompt with no dialog; an honest dialog on screen MUST read as blocked whatever the status says. `surface tag` MUST refuse an hc worker.

#### Scenario: Blocked hc worker
- **WHEN** an hc worker reports status `blocked`
- **THEN** `surface ready` exits 1 naming the blocked status

#### Scenario: Ready is not proof
- **WHEN** an hc worker reports `idle` and its screen shows an empty prompt
- **THEN** `surface ready` reports ready, and the docs do not call that proof that no dialog is open, since both signals come from the worker's own terminal output

#### Scenario: No surface flag
- **WHEN** `surface read fix-login` runs with no `--surface` for a worker launched with `--surface hc`
- **THEN** it reads that worker from hc's ledger

#### Scenario: Legacy surface named
- **WHEN** a worker verb runs with `--surface herdr`
- **THEN** it exits 2 saying `hc` is the only surface and the legacy herdr adapter moved to a plugin, and opens no ledger
