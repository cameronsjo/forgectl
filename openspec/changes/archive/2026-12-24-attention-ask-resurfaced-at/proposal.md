## Why

A snoozed ask comes back carrying only the time it was first asked. A reader that folds old questions folds it again at once, and nothing says it is back (cameronsjo/forgectl#1765).

## What Changes

- An ask row in `attention list --json` carries `resurfaced_at`, when its last snooze ended, once that snooze is over. `at` is unchanged.

Not in this change: the text view, `desk asks --json`, and the reader that will use the field.

## Capabilities

### Modified Capabilities

- `attention`: ask rows say when they came back from a snooze.

## Impact

- `internal/desk/ask/ask.go`, `internal/attention/queue.go`, `internal/cli/attention_unix.go`, `docs/commands/attention.md`.
- The field is new and optional, so existing readers of the JSON are unaffected.
