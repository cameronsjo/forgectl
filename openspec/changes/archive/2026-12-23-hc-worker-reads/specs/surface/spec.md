## ADDED Requirements

### Requirement: Prompt checks do not need the history
Under hc, when `hc read` cannot return a live worker's history whole, `surface ready` and `surface brief` SHALL judge the screen alone, and MUST treat the worker as unreadable when hc cannot return the screen whole either. `surface wait` and `surface read`, which look for a REPORT line, MUST treat an incomplete history of a live worker as unreadable.

#### Scenario: History cut off, screen whole
- **WHEN** hc reports a live worker's history incomplete and its screen complete, and the screen shows the empty input prompt
- **THEN** `surface ready` reports ready and `surface brief` proceeds

#### Scenario: Report read on a cut-off history
- **WHEN** hc reports a live worker's history incomplete
- **THEN** `surface read --report` exits 1 as unreadable, never as "no report yet"

### Requirement: Worker verbs never start a core
A worker launch SHALL record the socket its hc core listens on in the worker's ledger row. `surface list`, `read`, `ready`, `wait`, `brief` and `close` MUST NOT run any hc command for a worker unless a core listens for the current environment, because hc starts one otherwise.

#### Scenario: Old row
- **WHEN** a row records no socket and no core listens at the paths the environment selects
- **THEN** the verb runs no hc command and says the worker's core is not running

### Requirement: Worker verbs name a core that is down
When the worker's hc core is not running, each worker verb MUST say so rather than report the worker gone or unproven, and change nothing: `read`, `brief` and `close` exit 1, `ready` and `wait` exit 1 with state `core-not-running`, and `list` shows the row `unreadable` with that reason.

#### Scenario: Core down
- **WHEN** a worker's hc core is not running and `surface close` runs
- **THEN** it exits 1 saying the core is not running, runs no hc command, and keeps the ledger row

#### Scenario: Another core answers
- **WHEN** the recorded socket does not answer, this environment is not the launch's, and the core that answers it has another id
- **THEN** the verb reports the worker's core as not running, not an identity mismatch

#### Scenario: Core restarts during a wait
- **WHEN** the core is up at the first read of `surface wait` and stops answering later
- **THEN** the wait goes on until the core answers or `--timeout` passes
