## Why

`surface usage` prices a claude worker with no GitHub call, but a codex worker has no usage at all, and nothing but `surface wait` says when its turn ended (cameronsjo/forgectl#1241). Codex has one global `notify` slot, often in use, and no per-worker hook.

## What Changes

- `surface usage` reads a codex worker's session file under `CODEX_HOME/sessions` and reports its tokens and its last turn (`working`, `done`, `failed` or `aborted`). `--turns` lists every turn.
- `docs/herdr.md` documents polling `last_turn` as the way to tell that a codex turn ended.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: `surface usage` covers codex workers.

## Impact

- `internal/surface/worker/codexrollout.go`, `internal/cli/surface_usage.go`.
- Not in this change: per-turn usage for claude workers, prices for codex models, usage in `surface status` for codex, and `surface wait` reading the session file.
