## MODIFIED Requirements

### Requirement: menu scoped to one group
`forgectl menu <group>` SHALL accept a command name (keeping rows whose command path starts with it) or an area name (keeping `commands` rows in that area), keeping `header` and `first_run`. A name that is neither MUST be a usage error, exit 2 with code `usage_error` under `--json`, that lists every valid command and area name.

#### Scenario: One area
- **WHEN** `forgectl menu --json repos` is run
- **THEN** `pinned` and `recent` are empty and `commands` holds only rows whose `group` is `repos`

#### Scenario: Unknown group
- **WHEN** `forgectl menu --json nosuch` is run
- **THEN** stdout is empty, stderr holds one object with code `usage_error`, and the exit status is 2
