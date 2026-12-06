## Why

The folder-trust preflight refused a claude or codex launch whose harness had not trusted the folder, but a pi launch skipped it. pi workers are allowed on purpose (ADR-0010, 2026-10-08 amendment), so a pi worker into a repository with project resources pi asks about would start and sit at pi's trust prompt in a pane nobody watches.

Tracking: forgectl#1585 (CAM-2471). Also folds in the help-wording nits from forgectl#1587.

## What Changes

- A pi launch, worker or not, `--dry-run` included, is checked against pi's own trust store, `<agent dir>/trust.json` (`PI_CODING_AGENT_DIR`, else `~/.pi/agent`).
- It is refused only when pi 1.7.0 would ask: the folder has trust-requiring project resources, `defaultProjectTrust` is `ask`, and no saved decision covers the folder or a parent. A saved "Do not trust" counts as a decision.
- The error names `cd <repo root> && pi`, choose "Trust", `/quit`. forgectl never writes trust.
- `surface launch --help` says "Any other harness is refused, because forgectl has no worker posture for it."

## Capabilities

### Modified Capabilities

- `surface`: the folder trust preflight covers pi.

## Impact

- `internal/cli/surface_trust_pi.go` (new), `internal/cli/surface_trust.go`, `internal/cli/surface_worker.go`, `internal/cli/surface.go`, `docs/herdr.md`.
