## ADDED Requirements

### Requirement: Claude workers turn off prompt suggestions
A claude worker launch MUST set `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false` in the harness environment, overriding the profile's env, because a suggestion in the input box reads as typed text and `surface brief` refuses the worker. A launch that is not a worker, and a codex or pi worker, MUST NOT add the variable.

#### Scenario: Claude worker
- **WHEN** a claude worker launches with `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=true` in the profile's env
- **THEN** its environment carries exactly `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false`

#### Scenario: Person-facing launch
- **WHEN** `forgectl launch` starts claude for a person
- **THEN** forgectl adds no `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION`
