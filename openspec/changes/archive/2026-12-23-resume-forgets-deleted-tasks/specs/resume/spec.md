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
A snapshot SHALL drop a captured task when the claude process that was last seen with it still runs and no longer has it, provided that process either has other tasks left or has kept its list empty for at least a minute. In every other case the snapshot MUST keep the task.

#### Scenario: Delete one task, then exit
- **WHEN** a session with tasks 1 and 2 is snapshotted, deletes task 2, is snapshotted again and exits
- **THEN** `forgectl resume <id>` restores task 1 only

#### Scenario: Resumed without forgectl
- **WHEN** a session exits, is resumed with `claude --resume` and creates a new task
- **THEN** the next snapshot holds the new task and the ones captured before the exit
