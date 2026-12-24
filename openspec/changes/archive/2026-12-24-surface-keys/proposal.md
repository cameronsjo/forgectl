## Why

A coordinator has no supported way to press a key in a worker's terminal. A worker that stops at a question waits until a person reaches its terminal: `surface brief` refuses a blocked worker, and raw `hc keys` has no ownership check.

Tracking: cameronsjo/forgectl#1458.

## What Changes

- New `forgectl surface keys <name> <key>`. It presses one of `esc`, `up`, `down` or `tab` in a launched worker's own terminal, and only while that terminal shows Claude Code's question dialog with nothing answered.
- It never sends `enter` or `space`, and it refuses permission, folder-trust, plan-approval and MCP server dialogs.
- `surface keys` joins the verbs that refuse inside a worker.

Not in this change, because each needs the owner's decision on the issue: sending `enter` or `space`, and acting on Claude Code's MCP server approval dialog.

## Capabilities

### Modified Capabilities

- `surface`: a new verb, `keys`.

## Impact

- `internal/cli/surface_keys.go`, `internal/surface/hcadapter/keys.go`, `internal/herdr/ready/question.go`, `docs/herdr.md`, `README.md`, the bundled skill.
- It covers hc only, the one surface forgectl launches on.
