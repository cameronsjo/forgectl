## Why

`forgectl surface brief --surface hc` checks that the worker's input box is empty, then sends an Escape, then pastes and submits with `hc send`. Nothing re-reads the input box after the Escape, so text typed there since the first check (a person's draft) takes the paste on top of it or merged into it, and hc 0.1.21 can hold a paste for seconds while a draft sits there. forgectl reports success either way.

Tracking: cameronsjo/forgectl#1447 (Linear CAM-846).

## What Changes

- After the Escape, `surface brief` under hc reads the worker's screen again, every 200 ms for up to 2 s, until it shows the harness's input prompt with the input box empty.
- A box that does not read empty in time refuses at step `input`, naming the worker, with nothing typed or recorded. A dialog drawn after the Escape refuses at once. The box's text is never quoted.
- Because the Escape went out and nothing records it, the refusal holds the one-second Escape spacing, as an Escape of unknown delivery already does.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: a new requirement, hc brief empty input after the Escape.

## Impact

- `internal/cli/surface_hc.go` (`awaitEmptyInput`, `sendBriefHC`), `internal/cli/surface_brief.go` (wiring and help), `docs/herdr.md`.
- New `--json` `step` value `input` on a `refused` outcome. Additive (ADR-0008 rule 2).
- No change to the herdr path, which already reads the typed text back before Enter, or to `internal/surface/hcadapter`.
