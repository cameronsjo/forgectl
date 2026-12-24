## Why

A coordinator learns that a worker finished, got stuck or went quiet only by polling its screen or its report file. The c3 mod already reads `worker.done`, `worker.blocked` and `worker.idle` from `forgectl events feed --json`, but forgectl writes none of them (cameronsjo/forgectl#1613).

## What Changes

- Three event kinds, `worker.done`, `worker.blocked` and `worker.idle`, each naming one worker, validated per kind on write and on read.
- A worker launch from a Claude session records that session's id on the worker's roster row. The worker's events go to that session's feed and to no other.
- `surface event` writes the kind a turn makes. A claude worker's hooks now also cover a failed turn (`StopFailure`) and an open dialog (`Notification`).
- The launch wrapper that waits for the worker's program writes an event when the program ends before the worker reported.

## Capabilities

### New Capabilities

- `events`: worker events. The PR half of this capability is the open change `pr-events`.

### Modified Capabilities

- `surface`: worker hooks report failed turns and dialogs as well as turn starts and ends.

## Impact

- `internal/events`, `internal/surface/mail`, `internal/launch/workerhooks.go`, `internal/cli` (`surface event`, worker launch, trampoline).
- `repo` and `pr` become optional in the feed's JSON. Every `pr.*` event still carries both.
- Not in this change: a PR on a worker event, turn events from codex and pi workers, and following a coordinator across `/clear`, which gives it a new session id.
