## Why

The live flowchart (`desk show --live --layout flow`) draws steps, notes and the timeline, but a pipeline's retry checks and its counters are invisible, and a lens cannot name its steps or ask for the chart (cameronsjo/forgectl#1250).

## What Changes

- `[[step]]` takes `label`, `check` and `retry`. The chart shows the label, and draws a diamond after a step with a retry whose "no" branch loops back, with the retries used.
- `[[counter]]` names a field to total. The chart shows the totals above the timeline, with a rate per minute when asked.
- A top-level `layout` sets the live view's default. `--layout` overrides it.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `desk`: lens keys and the flowchart they draw.

## Impact

- `internal/runview` (lens, fold, counters), `internal/tui` (flowchart), `internal/cli/desk_runs*.go`, `internal/cli/desk_lens.go`.
- Existing lenses read as before.
