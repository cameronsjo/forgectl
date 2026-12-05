## ADDED Requirements

### Requirement: Code Mode sessions resume in Code Mode
`forgectl resume` SHALL read the last `{"type":"repl-mode"}` record for the session's own id in its transcript. When that record's `replMode` is `true`, resume MUST set `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in claude's exec environment, overriding any inherited or profile value, and `--dry-run` SHALL print it on an `env` line. When the transcript records no Code Mode, records it last as `false`, or cannot be read, resume MUST NOT set the variable.

#### Scenario: Code Mode session
- **WHEN** the session's transcript records `{"type":"repl-mode","replMode":true}` for its id and the operator runs `forgectl resume <id>`
- **THEN** claude is exec'd with `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in its environment

#### Scenario: Dry run
- **WHEN** the operator runs `forgectl resume --dry-run <id>` on that session
- **THEN** stdout carries an `env` line naming `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1`

#### Scenario: Ordinary session
- **WHEN** the session's transcript has no `repl-mode` record
- **THEN** claude's environment gains no `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE` from resume
