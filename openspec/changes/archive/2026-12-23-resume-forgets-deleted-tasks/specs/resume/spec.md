## MODIFIED Requirements

### Requirement: Snapshot never fails a turn
`forgectl resume snapshot` SHALL capture each live session's `/rename` name and task bodies into a per-session JSON record in forgectl's config directory, and MUST always exit 0. Repeated snapshots MUST merge by task id and MUST keep previously captured tasks, except a task the running session deleted.

#### Scenario: Stop hook snapshot
- **WHEN** `forgectl resume snapshot --quiet` runs and a write fails
- **THEN** the command exits 0 with nothing on stdout
- **AND** the failure is reported on stderr

#### Scenario: Fewer live tasks
- **WHEN** Claude Code deletes a session's task files as it exits and a later snapshot sees fewer tasks than an earlier one
- **THEN** the earlier tasks remain in the record

## ADDED Requirements

### Requirement: A task the session deleted stays deleted
A snapshot SHALL drop a captured task when the claude process last seen with it still runs without it and either has other tasks left, or was first seen with an empty list at least a minute earlier. In every other case the snapshot MUST keep the task, including while two processes run the session.

#### Scenario: Delete one task, then exit
- **WHEN** a session with tasks 1 and 2 is snapshotted, deletes task 2, is snapshotted again and exits
- **THEN** `forgectl resume <id>` restores task 1 only

#### Scenario: Session open in two terminals
- **WHEN** two claude processes run one session and one of them exits, removing the task files
- **THEN** later snapshots keep every captured task

#### Scenario: Resumed without forgectl
- **WHEN** a session exits, is resumed with `claude --resume` and creates a new task
- **THEN** the next snapshot holds the new task and the ones captured before the exit
