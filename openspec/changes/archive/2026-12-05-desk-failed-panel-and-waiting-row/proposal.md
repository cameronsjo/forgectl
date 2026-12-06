## Why

Two dashboard behaviours ship without a requirement: what the focus panel shows for a failed run (forgectl#1484), and the waiting row the dashboard reports over OSC 7501 (forgectl#1420). The reviews of forgectl#1583 and forgectl#1575 asked for both to be pinned, including the herdr-off case and the row's sibling record id.

Tracking: forgectl#1589, forgectl#1576.

## What Changes

- The desk spec gains a requirement for the failed-run focus panel: the log's last lines, inert, without the runner's `EXIT=` line, a batch's failed step first, and the end of a cut log's only line.
- The desk spec gains a requirement for the dashboard's waiting row: when it is sent (no herdr signal, including a herdr session with `notify_herdr` off or no herdr CLI), its sibling record id, and when it clears.
- No code change beyond what the same PR fixes; these describe shipped behaviour.

## Capabilities

### Modified Capabilities

- `desk`: four requirements added.

## Impact

- `openspec/specs/desk/spec.md` only.
