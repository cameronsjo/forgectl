## MODIFIED Requirements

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
- **THEN** it exits 2 saying legacy herdr, cmux, and tmux adapters moved to plugins, and opens no ledger
