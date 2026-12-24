## Why

Each session caps its own parallelism, but nothing caps the machine. Several sessions running test suites at once overload it (cameronsjo/forgectl#1498).

## What Changes

- New `forgectl slot run <command>`: waits in one machine-wide line for a slot, runs the command, and exits with its code.
- New `forgectl slot ls [--json]`: who holds a slot and who waits.
- `slot run` joins the pass-through verbs, and exits 75 when its wait runs out.

Not in this change: a config key for the size, named pools, and the scripts that adopt the verb.

## Capabilities

### New Capabilities

- `slot`: the machine-wide line for heavy runs.

### Modified Capabilities

- `agent-contract`: `slot run` in the codes outside the table.

## Impact

- New: `internal/slot`, `internal/cli/slot*.go`, `docs/commands/slot.md`.
- Changed: the module registry, the hub's shell area, `README.md`, `docs/exit-codes.md`.
