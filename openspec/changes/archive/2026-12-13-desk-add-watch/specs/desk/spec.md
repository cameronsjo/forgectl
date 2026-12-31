## ADDED Requirements

### Requirement: Watch with no deadline
`forgectl desk watch <name> --deadline 0` and `forgectl desk watch --responses <id> --deadline 0` MUST wait with no deadline, with or without a terminal on stdin. A run watch SHALL end only with the run, a skip, a lost run or a signal; a responses watch only when the ask is answered, is withdrawn, or on a signal. A `resume=` line such a watch prints MUST carry `--deadline 0`.

#### Scenario: No deadline
- **WHEN** an agent with no terminal on stdin runs `forgectl desk watch 17-fix --deadline 0` and the operator approves the item after more than 540 seconds
- **THEN** the watch is still running when the item starts
- **AND** it exits 0 when the run ends with rc 0, or 1 when it ends with another rc or the item is skipped

### Requirement: Add prints the watch command
`forgectl desk add --watch` SHALL print, as its last line, `watch=forgectl desk watch <name> --deadline 0`, followed by `--dir <dir>` when `--dir` was given, and under `--json` a `watch` field with the same command. A `--dir` that cannot be written as one shell word MUST be refused with exit 2 before anything is queued. Without `--watch` the output MUST NOT change.

#### Scenario: Add with --watch
- **WHEN** an agent runs `forgectl desk add ./merge.sh --what W --why Y --watch` and the item is queued as `17-merge`
- **THEN** the output ends with `watch=forgectl desk watch 17-merge --deadline 0`

### Requirement: Ask prints a no-deadline watch command
`forgectl desk ask --watch` SHALL print its `watch=` line as `forgectl desk watch --responses <id> --deadline 0` instead of the default `--deadline 540`, and under `--json` a `watch` field. The `watch=` line MUST name `--dir` when one was given.

#### Scenario: Ask with --watch
- **WHEN** an agent runs `forgectl desk ask --title T --watch` and the ask is recorded as `ask-1a2b3c4d`
- **THEN** the `watch=` line is `forgectl desk watch --responses ask-1a2b3c4d --deadline 0`
- **AND** that watch, with no terminal on stdin, exits 0 once the ask is answered, however long that takes, or 79 when it is withdrawn
