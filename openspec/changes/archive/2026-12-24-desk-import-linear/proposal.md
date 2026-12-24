## Why

An operator often keeps a checklist issue of things only they can do. Getting those items onto the desk means one `desk ask` per item, by hand, and nothing stops a second pass from asking twice (cameronsjo/forgectl#1395).

## What Changes

- `forgectl desk import-linear ISSUE-URL` reads the issue's description as markdown on stdin or from `--file`, and records one ask for each unchecked item.
- The heading above an item picks its bucket. Items under any other heading are left out and listed, unless `--bucket` names a bucket for them.
- Each ask's first link holds the item's identity, so importing again adds only new items.
- forgectl does not call Linear. It needs no Linear credential and stores none.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `desk`: a verb that imports asks from a checklist issue.

## Impact

- `internal/desk/ask` (`ParseChecklist`, `ParseLinearIssue`, `Store.Import`), `internal/cli/desk_import*.go`.
- Not in this change: fetching the issue from Linear, closing an ask when its item is ticked in Linear, and ticking the item when its ask is answered.
