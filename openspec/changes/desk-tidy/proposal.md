## Why

Asks outlive their work. An agent asks "approve this merge", the pull request merges another way, and the ask stays on the operator's list until someone withdraws it. The operator found asks up to 23 days old and asked for the panel to be rethought; asks that close themselves are the third step of moving the desk into the app.

## What Changes

- New flag `desk ask --until-merged OWNER/REPO#N` (repeatable, at most 5): the pull requests whose merge makes the ask moot, stored as `until_merged`.
- New verb `desk tidy`: withdraws each open or snoozed ask whose named pull requests have all merged, with the reason `merged: OWNER/REPO#N` and `via` `tidy`.
- It is a withdrawal, never an answer: nobody is notified and a watcher exits 79.

## Capabilities

### Modified Capabilities

- `desk`: asks that close when their pull requests merge.

## Impact

- `internal/desk/ask`: `UntilMerged`, `ParsePR`, `WithdrawRequest.Merged`. `internal/cli`: the flag and the verb. JSON is additive.
- `desk tidy` reads GitHub through `gh api` and writes nothing there.
- Related: CAM-2361, cameronsjo/forgectl#1391.
