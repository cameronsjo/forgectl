## Why

An external scheduler that drives `surface launch` cannot give a worker the credentials it needs to report back: the environment allowlist drops an API URL, a run id and a short-lived token (cameronsjo/forgectl#1239, gap 1). The owner decided on 2026-10-14 to loosen the worker environment for env-file credentials only.

## What Changes

- `surface launch --worktree` takes `--env-file <file>`: `KEY=value` lines from a private file, added to that worker's environment.
- Names that set how the worker itself runs are refused.
- ADR-0010 records the decision.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: worker launches take task credentials.

## Impact

- `internal/launch/credentialenv.go`, `internal/cli/surface_envfile.go`, `surface launch` flags.
- Not in this change, by the owner's decision: a per-worker `--settings` overlay and a per-worker plugin set.
