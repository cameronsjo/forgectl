## Why

A worker launched from a Claude session can message its coordinator, but forgectl never learns when a worker's turn ends: nothing runs `forgectl surface event`. So `surface send --watch` never sends its notice, and mail queued for a worker waits for someone's next `send`. The live spikes and reviews of the messaging work also left smaller gaps (cameronsjo/forgectl#1193).

## What Changes

- A claude worker launched from a Claude session runs `forgectl surface event --harness claude` at the start and end of each turn, through hooks in its `--settings`. The command is the launching forgectl's absolute path.
- That event records the worker's inbox socket, so a message reaches a worker launched with `--profile`, whose session registry is under another config dir.
- `FORGECTL_WORKER_LAUNCH` ties an event to one launch, so an older live worker of the same name cannot take the newer one's mail.
- The worker's environment carries `FORGECTL_BIN`, which the pi extension runs in place of whichever `forgectl` is first on `PATH`.
- The launch prints a note when the `forgectl` on the worker's `PATH` is another file, or missing.
- The flush an idle event runs sends notices first and starts no delivery after 5 seconds, because the worker waits for its hook.
- `surface send` takes `--text` (never read as a file or stdin) and `--file`. The reply line in a delivered message uses `--text`, so a reply that starts with `@` is not read as a file.
- The notice for an expired message quotes the recipient harness's words and says they are not an instruction.
- The help of `surface send` says delivery is at least once.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: worker launches report turns; `surface send` takes a literal text flag and a file flag.

## Impact

- `internal/launch` (`InvocationRequest.TurnHook`), `internal/surface/mail`, `internal/cli/surface_mail.go`, `internal/cli/surface_worker_mail.go`.
- Not in this change: an allow rule for `surface send`, a writable mail ledger for codex workers, Codex's `notify`, and loading the pi extension at launch.
