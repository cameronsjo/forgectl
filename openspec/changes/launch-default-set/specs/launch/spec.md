## ADDED Requirements

### Requirement: Writing launch defaults

forgectl SHALL provide `forgectl launch default set <field> <value>`, writing one field of `[launch.defaults]` in `config.toml`. It SHALL validate the resolved default posture with the same rules `forgectl launch doctor` applies, refuse an invalid value, unknown field, or empty value without writing, and preserve comments and every other table.

#### Scenario: Set a valid default

- **WHEN** the operator runs `forgectl launch default set effort high` and `high` is an accepted effort level
- **THEN** `[launch.defaults]` has `effort = "high"` and the command exits 0

#### Scenario: Accepted fields

- **WHEN** the field is one of `harness`, `model`, `effort`, or `permission`
- **THEN** it writes `harness`, `model`, `effort`, or `permission_mode` respectively under `[launch.defaults]`

#### Scenario: Invalid value is refused before any write

- **WHEN** the operator runs `forgectl launch default set effort turbo` and `turbo` is not an accepted effort level
- **THEN** config.toml is unchanged and the command exits 2 naming the accepted levels

#### Scenario: Invalid harness/model combination is refused

- **WHEN** `[launch.defaults]` sets `harness = "agy"` and the operator runs `forgectl launch default set model opus`
- **THEN** config.toml is unchanged and the command is refused, because a Claude model id cannot be used with the Antigravity CLI

#### Scenario: Unknown field is refused

- **WHEN** the operator runs `forgectl launch default set color blue`
- **THEN** the command exits 2 naming the accepted fields and config.toml is unchanged

#### Scenario: Comments and other tables are preserved

- **WHEN** config.toml holds a commented-out key and a `[[launch.project]]` block, and the operator runs `forgectl launch default set model sonnet`
- **THEN** the commented-out key and the `[[launch.project]]` block are left unchanged and `model = "sonnet"` is written under `[launch.defaults]`
