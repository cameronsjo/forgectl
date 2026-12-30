## MODIFIED Requirements

### Requirement: config shows every key with provenance
`forgectl config` SHALL print every config key as a dotted key, each marked `(set)` when the file supplied it or `(default)` when a built-in fallback applies, and SHALL list unrecognized keys that bound to no field. It MUST NOT accept positional arguments and MUST exit 0 even when it reports a decode error.

#### Scenario: Misspelled key
- **WHEN** the file sets `[clean] default_roott = "x"`
- **THEN** `forgectl config` lists `clean.default_roott` as unrecognized
- **AND** `clean.default_root` is marked `(default)`

### Requirement: init scaffolds missing sections only
`forgectl init` SHALL create `config.toml` with every section as a commented template, and on an existing file SHALL add only the missing sections, never editing, reordering or removing a section already present. Rerunning it MUST be a no-op once every section exists. `--dry-run` MUST list what would be added and write nothing.

#### Scenario: Rerun after an edit
- **WHEN** `config.toml` already has a hand-edited `[clean]` section and `forgectl init` is run
- **THEN** `[clean]` is reported as already present and its bytes are unchanged

#### Scenario: Dry run
- **WHEN** `forgectl init --dry-run` is run
- **THEN** it prints the sections it would add and the file on disk is unchanged
