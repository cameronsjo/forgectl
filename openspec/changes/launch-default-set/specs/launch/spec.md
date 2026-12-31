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

### Requirement: Per-harness launch defaults

A `[launch.defaults.<harness>]` block SHALL override the top-level `[launch.defaults]` scalars for its built-in harness (claude, codex, pi, agy) when that harness launches, SHALL lose to a matched `[[launch.project]]` block, and SHALL NOT leak to any other harness. `forgectl launch default set <harness> <field> <value>` SHALL write one such field, validated in that harness's context. A config with no per-harness block SHALL resolve unchanged.

#### Scenario: Claude and agy carry independent models

- **WHEN** `[launch.defaults.claude]` sets `model = "opus"` and `[launch.defaults.agy]` sets `model = "Gemini Carbon (High)"`
- **THEN** a claude launch resolves `model = "opus"` and an agy launch (via a project block or `--harness agy`) resolves `model = "Gemini Carbon (High)"`, with no cross-harness leak

#### Scenario: Per-harness value validated in its harness context

- **WHEN** the operator runs `forgectl launch default set agy model opus` and the default harness is claude
- **THEN** config.toml is unchanged and the command is refused, because a Claude model id cannot be used with the Antigravity CLI

#### Scenario: Pi takes only model

- **WHEN** the operator runs `forgectl launch default set pi permission plan`
- **THEN** the command exits 2 saying pi manages its own permission posture, and config.toml is unchanged

#### Scenario: Project block beats the per-harness default

- **WHEN** `[launch.defaults.claude]` sets `model = "sonnet"` and a matched `[[launch.project]]` block sets `model = "opus"`
- **THEN** the resolved model is `opus`

#### Scenario: Project posture survives a harness override

- **WHEN** `[launch.defaults.agy]` sets `permission_mode = "bypassPermissions"` and `allow_danger = true`, the matched `[[launch.project]]` block sets `permission_mode = "plan"` and `allow_danger = false`, and the operator runs `forgectl launch --harness agy`
- **THEN** agy launches under `plan` with `allow_danger = false`, and `forgectl launch which --harness agy` reports the same

#### Scenario: A harness override keeps project posture but drops its model and effort

- **WHEN** a matched `[[launch.project]]` block sets `model = "opus"` and `effort = "high"`, `[launch.defaults.claude]` sets `model = "sonnet"`, and the operator runs `forgectl launch --harness agy`
- **THEN** agy keeps the project block's permission mode, `allow_danger`, approval policy, sandbox and provider but not its `model` or `effort`, and does not carry over the `[launch.defaults.claude]` block it switched away from

### Requirement: launch which says whether effort was configured

`forgectl launch which --json` SHALL carry `effort_source` beside a non-empty `effort`: `"configured"` when a layer of config set the level, `"derived"` when forgectl picked it for the resolved model. It SHALL be absent when `effort` is empty.

#### Scenario: Derived effort

- **WHEN** the resolved model is `opus`, no layer sets `effort`, and the operator runs `forgectl launch which --json`
- **THEN** `effort` is `medium` and `effort_source` is `derived`

#### Scenario: Configured effort that equals the derived one

- **WHEN** the resolved model is `opus` and `[launch.defaults]` sets `effort = "medium"`
- **THEN** `effort_source` is `configured`
