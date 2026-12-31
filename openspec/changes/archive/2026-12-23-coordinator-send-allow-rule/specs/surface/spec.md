## ADDED Requirements

### Requirement: acceptEdits workers message the coordinator without a prompt
A claude worker launched in `acceptEdits` SHALL carry an allow rule for `forgectl surface send coordinator` in its `--settings`. The rule MUST NOT cover any other recipient, and a worker in another permission mode MUST NOT get it.

#### Scenario: acceptEdits worker reports back
- **WHEN** a claude worker is launched with `[launch.worker] permission_mode = "acceptEdits"`
- **THEN** its `--settings` allow `Bash(forgectl surface send coordinator *)` and no other `surface send` command

#### Scenario: Worker in another mode
- **WHEN** a claude worker is launched in `auto` or `plan`
- **THEN** its `--settings` carry no allow rule for `surface send`
