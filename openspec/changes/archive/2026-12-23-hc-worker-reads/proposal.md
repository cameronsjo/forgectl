## Why

Follow-up briefs to idle hc workers failed for reasons that had nothing to do with the worker.

- Claude Code draws a predicted next prompt, dim, in an empty input box. `hc read` returns text with no attributes, so `surface brief` took it for a draft and refused.
- `surface ready` and `surface brief` failed when hc could not return the worker's whole history, though both judge only the prompt at the bottom of the screen.
- Every hc command starts a core when none answers. A verb that read or closed a worker whose core was down started a fresh one and then reported on that.

Tracking: cameronsjo/forgectl#1471, cameronsjo/forgectl#1448.

## What Changes

- Every claude worker launch sets `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false`, the way it already sets `FAMILIAR_QUESTION_AUTO_OPEN=0`.
- `ready` and `brief` read the screen alone when the history is incomplete. `wait` and `read` keep the strict read.
- A worker launch records the core's socket as `hc_socket`. `list`, `read`, `ready`, `wait`, `brief` and `close` run hc only when a core listens, and otherwise say the worker's core is not running.

## Capabilities

### Modified Capabilities

- `launch`: claude worker environment turns off prompt suggestions.
- `surface`: prompt checks without the history; worker verbs never start a core.

## Impact

- `internal/launch/invocation.go`, `internal/surface/hcadapter` (`running.go`, `worker.go`, `close.go`), `internal/surface/worker/ledger.go`, `internal/cli/surface_*.go`, `docs/herdr.md`.
- Ledger: new `hc_socket` row field without a version change. An older forgectl refuses a ledger holding it, as with earlier added fields.
- `--json`: new `state` value `core-not-running` on `ready` and `wait` (additive).
- After a reboot, `close` and `list` no longer start the core themselves; run `hc server status` first.
- `surface forget` and `surface prune` still start a core: a running core is what proves a terminal gone.
