## MODIFIED Requirements

### Requirement: Degradation and strict mode
A degraded host SHALL still exit 0 by default. `--strict` MUST exit 1 whenever any host produced a degradation note, after writing the rows that did load. When no source can be read at all, `list`, `pick`, `clone` and `worktree` MUST exit 1 with `no project source could be read` after printing the notes, never reporting an empty account. When `list --json` fails before writing rows, the notes MUST go inside the one failure object's `error` instead of lines before it. A machine with no `tea` binary SHALL add no note.

#### Scenario: Strict with a degraded host
- **WHEN** GitHub fails and the operator runs `projects list --json --strict`
- **THEN** the loaded rows are written to stdout and the command exits 1

#### Scenario: Every source fails
- **WHEN** the projects root is missing, GitHub fails, and Gitea is absent
- **THEN** the command exits 1 with `no project source could be read`

#### Scenario: Every source fails under --json
- **WHEN** the same inventory is asked for with `projects list --json`
- **THEN** stdout is empty and stderr is one JSON object whose `error` holds the message and each note
