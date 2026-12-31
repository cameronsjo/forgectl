## MODIFIED Requirements

### Requirement: Dashboard waiting row
While items wait for approval, the dashboard SHALL report `blocked` with `kind=permission` and `<N> waiting` over OSC 7501, under the record id `forgectl-desk` (a sibling of the `forgectl` id), or as the root record on a host that takes only that (herdr-core, herdr-app) outside tmux, screen and zellij. It MUST clear the row when there is nothing to report and when it exits, and SHALL re-assert the row after each TTY item ends, with `clear` when there is nothing to report.

#### Scenario: Items wait
- **WHEN** the dashboard runs outside herdr and two items wait
- **THEN** it reports `blocked` with `2 waiting` under `id=forgectl-desk`

#### Scenario: Root-record host
- **WHEN** the dashboard runs on a host that takes only the root record and two items wait
- **THEN** it reports `blocked` with `2 waiting` as the root record, with no id

#### Scenario: Root-record host under a multiplexer
- **WHEN** the dashboard runs in a tmux, screen or zellij pane on a host that takes only the root record and two items wait
- **THEN** it reports `blocked` with `2 waiting` under `id=forgectl-desk`

#### Scenario: A TTY item's own report
- **WHEN** a TTY item that ran forgectl ends while items still wait
- **THEN** the dashboard sends its waiting count again on its next scan

#### Scenario: A TTY item ends with nothing to report
- **WHEN** a TTY item exits 0 and no items wait
- **THEN** the dashboard sends `clear`, even if it had raised no row

## ADDED Requirements

### Requirement: Dashboard reports a TTY item's outcome
While a TTY item has the terminal, the dashboard SHALL report `working`, `<item> running`. A TTY item that exits non-zero SHALL be reported as `blocked` with no kind, `<item>: exit <rc> · log <path>`, until the next TTY item starts or the dashboard exits, after the waiting count while items wait. An item's failure MUST NOT be reported as `state=error`.

#### Scenario: A TTY item fails
- **WHEN** TTY item `232-eval` exits 1 and no items wait
- **THEN** the dashboard reports `blocked`, `232-eval: exit 1 · log ~/<desk>/done/232-eval.log`, and no `state=error`

#### Scenario: Items wait after a failure
- **WHEN** two items wait after TTY item `232-eval` failed
- **THEN** the dashboard reports `blocked` with `kind=permission`, `2 waiting · 232-eval: exit 1 · log <path>`

#### Scenario: The next item starts
- **WHEN** another TTY item starts after a failure
- **THEN** the dashboard reports `working` with that item's name and drops the failure

### Requirement: Dashboard reports its own crash
When the dashboard crashes (a panic, whether the TUI recovered it or it is still unwinding), it SHALL report `error` with `desk stopped unexpectedly`, whatever it reported before. Every other return MUST clear the row.

#### Scenario: Dashboard panics
- **WHEN** the dashboard panics after a TTY item failed
- **THEN** it reports `error`, `desk stopped unexpectedly`

#### Scenario: Operator quits
- **WHEN** the operator quits the dashboard after a TTY item failed
- **THEN** it sends `clear`

### Requirement: No program status from inside a desk item on a root-record host
A forgectl process with `FORGECTL_DESK_ITEM` set MUST NOT write OSC 7501 on a host that takes only the terminal's root record, since that record is the dashboard's. Under tmux, screen or zellij, where reports carry an id even on such a host, it SHALL report as any other forgectl process does. On a host that takes id'd records it SHALL report as any other forgectl process does.

#### Scenario: A failing forgectl inside a TTY item on herdr-app
- **WHEN** a TTY item runs a forgectl command that fails, in a herdr-app terminal
- **THEN** that command writes no OSC 7501 report

#### Scenario: The same on an id'd host
- **WHEN** the same item runs in a cmux terminal
- **THEN** the command reports under `id=forgectl` as usual
