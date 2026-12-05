## Why

Claude Code refuses to resume a session that was started in Code Mode (`CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1`) unless the resuming process sets it too. `forgectl resume <id>` neither recorded nor forwarded the variable, so resuming any Code Mode session failed with "This session was started in Code Mode (experimental), which is off, so it can't be resumed", and `resume restart` hit the same wall.

Tracking: forgectl#1534.

## What Changes

- `forgectl resume` reads the session's transcript for Claude Code's `repl-mode` record. When the last one for that session is `replMode: true`, it sets `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in claude's exec environment, over any inherited or profile value, and says so on stderr.
- `forgectl resume --dry-run` prints the variable on an `env` line when it will be set.
- Sessions that never used Code Mode, or left it, get no variable. No flag is added.

## Capabilities

### Modified Capabilities

- `resume`: Code Mode sessions resume in Code Mode.

## Impact

- `internal/resume/code_mode.go` (detection), `internal/cli/resume.go` (env and dry-run), `docs/commands/resume.md`.
- No change to the snapshot store: the transcript already holds the record durably, and `Snapshot` deliberately does not copy durable data.
