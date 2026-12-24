## Why

`surface send` prints `sent` and exits 0 when the recipient's harness took the message, which reads as "the agent has it". It may not: a bypass-mode Claude Code session held a message for 27 minutes, and Codex stored one for a TUI that had quit. Neither says so to forgectl (cameronsjo/forgectl#1194).

## What Changes

- The detail of a sent message names what its harness leaves open, in `surface send` and in `surface inbox --json`.
- The help of `surface send`, `surface inbox` and `surface flush` says what `sent` promises.
- `docs/herdr.md` and the skill forgectl ships say the same to a coordinator.
- No status, exit code or JSON key changes.

## Impact

- `internal/surface/mail`, `internal/cli/surface_mail.go` (help text), `internal/skill`, `docs/herdr.md`.
