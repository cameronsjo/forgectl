## ADDED Requirements

### Requirement: Claude workers turn off question auto-open
A claude worker launch MUST set `FAMILIAR_QUESTION_AUTO_OPEN=0` in the harness environment, overriding an inherited value and the profile's env, because another agent types into a worker's pane. A launch that is not a worker, and a codex or pi worker, MUST NOT add the variable.

#### Scenario: Claude worker
- **WHEN** a claude worker launches with `FAMILIAR_QUESTION_AUTO_OPEN=1` inherited and in the profile's env
- **THEN** its environment carries exactly `FAMILIAR_QUESTION_AUTO_OPEN=0`

#### Scenario: Person-facing launch
- **WHEN** `forgectl launch` starts claude for a person
- **THEN** forgectl adds no `FAMILIAR_QUESTION_AUTO_OPEN`
