## ADDED Requirements

### Requirement: hc close re-checks identity
Under hc, `surface close` MUST check the terminal's address, creation time and `forgectl.surface` label with `hc get` immediately before `hc kill` and again immediately before `hc rm`. When the check after `hc kill` finds the address empty or holding another terminal, close MUST NOT run `hc rm` and SHALL report the worker closed.

#### Scenario: Address reused while kill runs
- **WHEN** the worker's terminal is removed during `hc kill` and another terminal takes its address
- **THEN** `surface close` reports the worker closed and does not run `hc rm` on the newcomer

## MODIFIED Requirements

### Requirement: hc briefs and close
Under hc, `surface brief` MUST refuse unless the worker's status is `idle` or `done` and its screen shows the harness's empty input prompt with no dialog, MUST NOT pass `--force` to `hc send`, and SHALL record the brief's marker after the Escape and before sending. `surface close` SHALL run `hc kill` and then `hc rm`, subject to the identity re-check (hc close re-checks identity).

#### Scenario: Forged idle over a dialog
- **WHEN** an hc worker reports status `idle` while its screen shows a permission prompt
- **THEN** `surface brief` reports `refused` and types nothing

#### Scenario: Forged prompt under a dialog
- **WHEN** a permission prompt is open and something printed an empty prompt under it
- **THEN** `surface brief` sends an Escape before the paste, so the dialog is declined rather than answered

#### Scenario: Brief to a blocked worker
- **WHEN** an hc worker reports status `blocked`
- **THEN** `surface brief` reports `refused` and types nothing

#### Scenario: Close removes the terminal
- **WHEN** `surface close x --surface hc` runs on a live hc worker
- **THEN** its terminal is killed and removed, and `hc get` no longer finds it
