## Why

A worker started with `surface launch --worktree` gets exit 2 from `forgectl surface send coordinator`. Every worker launch sets `FORGECTL_DRAIN_WORKER`, but no launch ever set `FORGECTL_WORKER` or `FORGECTL_LEDGER` or wrote the mail roster: that wiring was left as T5 of `docs/plans/2026-09-28-forgectl-surface-send.md`. The send refuses a worker it cannot name, so a worker cannot wake the session that launched it.

Tracking: CAM-2939 (Linear).

## What Changes

- A worker launch from a Claude session records that session as `coordinator`, and the worker under its own name, in the session's mail roster before the worker starts.
- The worker's environment carries `FORGECTL_WORKER` and `FORGECTL_LEDGER`, set after the worker allowlist and the profile's env.
- A launcher that is not a Claude session has no inbox to reach, so its worker gets neither variable. Its send still exits 2, with a message that says why.
- `coordinator` and `forgectl` are refused as worker names, because the roster reserves them.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: a worker launch connects the worker to its coordinator's mail ledger.

## Impact

- `internal/cli/surface_worker.go`, new `internal/cli/surface_worker_mail.go`, `internal/surface/mail` (`FileRoster.Register`, `CoordinatorName`), `internal/launch/invocation.go` (`InvocationRequest.WorkerEnv`).
- Not in this change: turn-event hooks, `crossSessionInbound` for workers, and the codex and pi inbound wiring. A coordinator's message to such a worker can stay queued.
