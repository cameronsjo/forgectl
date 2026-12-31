## Why

A claude worker in `acceptEdits` stops at a permission prompt every time it messages its coordinator, because `forgectl surface send` is not on the worker's allow list. Nobody watches that prompt, so the report the coordinator is waiting for does not arrive (cameronsjo/forgectl#1193).

## What Changes

- The allow list of an `acceptEdits` worker gains `Bash(forgectl surface send coordinator *)`.
- A send to any other recipient still prompts. Workers in `auto` and `plan` are unchanged.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: an `acceptEdits` worker's message to its coordinator needs no prompt.

## Impact

- `internal/launch` (`workerClaudeEditSettings`), `docs/herdr.md`, ADR-0010.
