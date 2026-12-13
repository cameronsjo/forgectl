## Why

After `forgectl desk add`, an agent has to start `forgectl desk watch <name>` itself to hear when the run ends. Run from an agent, with no terminal and no `--deadline`, that watch gives up after 540 seconds with exit 75, which reads as "deadline passed" when the operator simply took longer to approve. `--deadline 0` already waits with no limit, but nothing hands the agent that command.

Tracking: CAM-2554.

## What Changes

- `desk add --watch` prints one more line after `name=`, `kind=`, `sha256=` and `duplicate=`: `watch=forgectl desk watch <name> --deadline 0` (plus `--dir` when one was given), and `--json` adds a `watch` field. A `--dir` the line could not name is refused before anything is queued.
- `desk ask --watch` prints its `watch=` line with `--deadline 0` instead of `--deadline 540`, and `--json` adds a `watch` field. With `FORGECTL_DESK_ASKS_HOST` set, `--watch` goes to the host, which prints the line.
- The `watch=` line of `desk ask` names `--dir` when one was given, so it watches the same desk.
- `--deadline 0` is stated as "no deadline" in the help, the docs and the spec: the watch ends only with the run (0 or 1), a skip (1) or a signal, and a responses watch only when the ask is answered (0) or withdrawn (79). The code already behaved this way; tests now pin it past the default deadline.

## Capabilities

### Modified Capabilities

- `desk`: `desk add --watch` and `desk ask --watch` print a no-deadline watch command; `--deadline 0` means no deadline.

## Impact

- `internal/cli/desk.go`, `desk_unix.go`, `desk_ask.go`, `desk_ask_unix.go`, `desk_asks_remote.go`, their tests, `docs/commands/desk.md`.
