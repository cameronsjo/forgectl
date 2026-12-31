## ADDED Requirements

### Requirement: New values read back the same elsewhere
`env set` SHALL write a value so that forgectl, `bash` sourcing the file, and python-dotenv all read it back unchanged, whenever one form does that for all three. Where none does, forgectl MUST still read it back unchanged, and `docs/commands/env.md` SHALL list the case. Changing how new values are written MUST NOT change how a value already on disk is read.

#### Scenario: Apostrophe and a dollar sign bash leaves alone
- **WHEN** the value `it's 5$` is piped into `env set`
- **THEN** forgectl, bash and python-dotenv each read back `it's 5$`

#### Scenario: Multi-line value
- **WHEN** a PEM key is piped into `env set` on a file with LF line endings
- **THEN** forgectl, bash and python-dotenv each read back the same lines

#### Scenario: No form suits all three
- **WHEN** the value `it's $5` is piped into `env set`
- **THEN** forgectl and bash read it back unchanged

### Requirement: Setting a key keeps its trailing comment
When the key's current value is quoted and followed by a comment, `env set` MUST keep that comment, with its leading whitespace, after the new value, and MUST quote the new value. `env redact` MUST still mask the comment.

#### Scenario: Rotate a commented key
- **WHEN** `.env` holds `K="old" # rotate quarterly` and `new` is piped into `env set K`
- **THEN** the line becomes `K='new' # rotate quarterly`
