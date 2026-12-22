## ADDED Requirements

### Requirement: Removed surface names
`surface launch --surface rex` MUST be refused with the same error as a name that never existed, and that error SHALL name `hc`. A `[surface.rex]` table left in the config file MUST NOT make the file fail to load.

#### Scenario: Launch on a removed surface
- **WHEN** the user runs `forgectl surface launch . --surface rex`
- **THEN** it is refused as an unknown surface backend, expecting `hc`, and nothing is created

#### Scenario: Old config table
- **WHEN** the config file still has `[surface.rex]`
- **THEN** the file loads and its other tables apply

### Requirement: Saved references to a removed surface
A ledger row whose reference names Rex MUST still decode. `surface list` SHALL show it as `unreadable` with a reason saying Rex is no longer supported, and MUST NOT fail the list.

#### Scenario: Listing a saved Rex row
- **WHEN** `surface list` reads a ledger row whose reference names Rex
- **THEN** the row is listed, its reason says Rex is no longer supported, and the other rows are listed

## MODIFIED Requirements

### Requirement: Handoff checks
A handoff MUST run every check the plain interactive launch runs (target, name rules, binary policy, settings root, folder trust), unchanged. `--parent` and `--herdr-space` SHALL place its hc terminal as they place an hc worker. Inline brief text, any surface but hc, a missing `--name`, and `--profile`, `--model` or `--inherit-mode` MUST be refused.

#### Scenario: Handoff above the posture ceiling
- **WHEN** a handoff's interactive profile sets claude `permission_mode` above `auto`, or codex `sandbox` above `workspace-write` or `approval_policy` above `on-request`
- **THEN** the handoff is refused before hc is called, and the same profile still launches without `--brief`

#### Scenario: Handoff into an untrusted folder
- **WHEN** a claude handoff targets a folder the account has not trusted
- **THEN** the launch exits non-zero before hc is called

#### Scenario: Handoff on another surface
- **WHEN** `--brief @handoff.md` without `--worktree` is given with `--surface herdr` or an unknown name
- **THEN** the launch exits 2
