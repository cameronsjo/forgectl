# slot Specification

## Purpose
`forgectl slot` gives every session on a machine one shared limit on heavy runs: `run` waits in one line for a slot and then runs a command, and `ls` shows who runs and who waits.

## Requirements

### Requirement: Unix only
`forgectl slot run` and `slot ls` SHALL work only on a Unix system. On any other system each MUST exit 2, and `slot run` MUST NOT run the command.

#### Scenario: Non-Unix host
- **WHEN** `forgectl slot ls` runs on a non-Unix system
- **THEN** it exits 2

### Requirement: One machine-wide line with a limit
`slot run` SHALL start its command only when no live caller is ahead of it in the line and fewer than `--max` live callers hold a slot. `--max` SHALL default to the performance cores on Apple silicon and the CPU count elsewhere, and MUST be at least 1.

#### Scenario: Limit reached
- **WHEN** one caller holds a slot and `forgectl slot run --max 1 -- true` starts
- **THEN** `true` does not run until that caller's slot is free

#### Scenario: Higher limit behind a waiting caller
- **WHEN** a caller with `--max 1` waits and one with `--max 5` joins behind it
- **THEN** the first starts before the second

### Requirement: A waiting caller says so
A caller with no free slot on arrival SHALL print one line to stderr with its wait limit, how many run, how many are ahead, and the caller just ahead or, with nobody ahead, the longest-running one. It SHALL print one more line when it starts. A caller that starts at once, or that has `--wait 0`, MUST print neither.

#### Scenario: Queued behind one run
- **WHEN** `slot run --max 1` starts while another caller holds the slot
- **THEN** stderr names that caller's program, pid and directory

### Requirement: The wait is bounded
A caller SHALL leave the line after `--wait` (default 30 minutes; 0 does not wait), exit 75, and MUST NOT run the command. A waiting caller still in the line 5 seconds after its wait ended (a suspended one) MUST NOT hold up the others.

#### Scenario: Wait runs out
- **WHEN** `forgectl slot run --max 1 --wait 1s -- true` waits a second behind a held slot
- **THEN** it exits 75 and `true` did not run

### Requirement: A dead caller frees its place
A caller's slot or place in the line SHALL be free as soon as its `slot run` process has died, however it died.

#### Scenario: Holder killed
- **WHEN** the only holder is killed with SIGKILL
- **THEN** the next caller gets the slot

### Requirement: The command's own exit code and signals
`slot run` SHALL run the command on its own stdin, stdout and stderr and exit with its code, or 128 plus the signal that killed it. It SHALL pass SIGINT, SIGQUIT, SIGTERM and SIGHUP on to the command, except a SIGINT or SIGQUIT while it is in the terminal's foreground group, and hold the slot until the command has ended. A command that is not found MUST exit 2 before joining the line.

#### Scenario: Failing command
- **WHEN** `forgectl slot run -- sh -c 'exit 7'` runs
- **THEN** it exits 7 and forgectl writes nothing of its own

#### Scenario: SIGTERM to slot run
- **WHEN** `slot run` gets SIGTERM while its command runs
- **THEN** the command gets SIGTERM and `slot run` exits with the command's status

### Requirement: Nested runs share the outer slot
A `slot run` started inside a command that holds a live slot SHALL run its command at once without taking another. A `FORGECTL_SLOT` naming a slot nobody holds MUST be ignored.

#### Scenario: Wrapped script calls a wrapped script
- **WHEN** a command under `slot run --max 1` calls `forgectl slot run --max 1 -- true`
- **THEN** `true` runs without waiting

### Requirement: Listing the line
`slot ls` SHALL print the callers that hold a slot and those waiting, in order. `--json` SHALL print `default_max`, `running` and `waiting`, each caller with `pid`, `program`, `dir` and `since`, and empty lists as `[]`. A command's arguments MUST NOT be recorded or shown.

#### Scenario: Nothing running
- **WHEN** `forgectl slot ls --json` runs with an empty line
- **THEN** `running` and `waiting` are `[]` and the exit code is 0
