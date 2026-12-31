## Why

A snapshot kept every task id it had ever seen, because Claude Code deletes task files when a session exits. That also kept a task the session deleted on purpose, and `forgectl resume` brought it back with its old status.

Tracking: cameronsjo/forgectl#1704.

## What Changes

- Each snapshot records which claude process it saw and which tasks that process had. A task goes when the same process, still running, no longer has it and still has other tasks.
- An emptied list looks like an exit cleanup, so its tasks go only when a snapshot finds it still empty a minute after one first did.
- Every other absence keeps the task, as before: an exit, a new process that never had the task, an unreadable directory, a file caught mid-write.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `resume`: snapshots drop a task the running session deleted.

## Impact

- `internal/resume` (`deletions.go`, `snapshot.go`, `store.go`). Records gain `proc`, `seen_tasks` and `empty_since`; an older forgectl ignores them.
- A snapshot that finds a task newly missing waits 200 ms, once a pass, and reads the store and the directory again.
- Docs: `docs/commands/resume.md`.
