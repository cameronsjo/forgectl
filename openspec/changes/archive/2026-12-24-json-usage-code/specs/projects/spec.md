## ADDED Requirements

### Requirement: Failed JSON listing is one object
When `projects list --json` fails after querying and before writing rows, the degradation notes MUST go inside the one failure object's `error`, not on lines before it.

#### Scenario: Every source fails under --json
- **WHEN** no source can be read and the operator runs `projects list --json`
- **THEN** stdout is empty and stderr is one JSON object whose `error` holds the message and each note
