## MODIFIED Requirements

### Requirement: Explicit backend
`surface launch [target]` MUST require `--surface` naming `hc`, the only surface forgectl launches on; there is no default and no detection. A bare target name SHALL resolve beneath the projects root by exact match and an ambiguous name MUST be refused; a path may be anywhere. `--harness` overrides the profile's harness, and `--name` overrides the display name.

#### Scenario: Missing backend
- **WHEN** the user runs `forgectl surface launch .` without `--surface`
- **THEN** the launch is refused and no surface is created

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
- **THEN** it exits 2 saying legacy herdr and tmux adapters moved to plugins, and opens no ledger

### Requirement: Removed surface names
`surface launch --surface rex` and `--surface cmux` MUST be refused with the same error as a name that never existed, and that error SHALL name `hc`. A worker verb given `--surface cmux` MUST likewise refuse it as an unknown name. A `[surface.rex]` table left in the config file MUST NOT make the file fail to load.

#### Scenario: Launch on a removed surface
- **WHEN** the user runs `forgectl surface launch . --surface rex` or `--surface cmux`
- **THEN** it is refused as an unknown surface backend, expecting `hc`, and nothing is created

#### Scenario: Old config table
- **WHEN** the config file still has `[surface.rex]`
- **THEN** the file loads and its other tables apply

### Requirement: Saved references to a removed surface
A ledger row whose reference names Rex or cmux MUST still decode. `surface list` SHALL show it as `unreadable` with a reason saying that surface is no longer supported, and MUST NOT fail the list.

#### Scenario: Listing a saved Rex row
- **WHEN** `surface list` reads a ledger row whose reference names Rex or cmux
- **THEN** the row is listed, its reason says that surface is no longer supported, and the other rows are listed
