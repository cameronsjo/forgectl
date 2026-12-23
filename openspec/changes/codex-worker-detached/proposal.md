## Why

After `/new` in a Codex worker's TUI, the mail roster keeps the abandoned thread. `surface send` queues messages there and reports them `sent`, but the worker never sees them (cameronsjo/forgectl#1254).

## What Changes

- A Codex turn on a thread other than the worker's marks the worker detached in the roster (`detached_to`). The worker's thread, state and watchers stay as they were.
- Messages to a detached worker stay queued (`send` exits 75), and the detail names both threads.
- A turn on the worker's own thread clears the mark, and its queued messages are retried at once.

The roster does not follow the worker to the new thread: Codex's notify does not say whether another thread is the operator's `/new` or one Codex runs beside the worker's.

Two limits follow from that:

- A message sent after `/new` but before the new thread's first turn ends still goes to the abandoned thread, because nothing has told forgectl yet. If Codex runs it there, that turn reads as the worker's own and clears the mark.
- If Codex reports a turn on a side thread that is not title generation, an idle worker is marked detached although it never moved. Its mail waits until its own thread takes a turn, and expires with a notice to the sender after the 30-minute limit.

## Impact

- `internal/surface/mail`, `internal/cli/surface_mail.go` (help text).
