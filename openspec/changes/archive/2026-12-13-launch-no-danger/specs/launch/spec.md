## ADDED Requirements

### Requirement: Per-launch switch turns allow_danger off
`forgectl launch` MUST accept a leading forgectl-owned `--no-danger` flag, and MUST read `FORGECTL_LAUNCH_NO_DANGER`, as a switch that withholds `--allow-dangerously-skip-permissions` from every posture of that launch, whatever `allow_danger` says.

#### Scenario: Config on, switch on
- **WHEN** `allow_danger = true` and the operator runs `forgectl launch --no-danger` on a terminal
- **THEN** the argv omits `--allow-dangerously-skip-permissions`
- **AND** keeps `--permission-mode` and the rest of the posture

### Requirement: The allow_danger switch only removes
With `allow_danger` off, a launch under the switch MUST build the same argv as one without it. The switch MUST never add `--allow-dangerously-skip-permissions`.

#### Scenario: Config off, switch on
- **WHEN** `allow_danger = false` and the operator runs `forgectl launch --no-danger -- "task"`
- **THEN** the argv equals that of `forgectl launch -- "task"`

### Requirement: The allow_danger switch fails closed
Under the switch, a launch MUST be refused before any harness starts when the profile's `permission_mode` is `bypassPermissions` or the arguments carry `--allow-dangerously-skip-permissions`, `--dangerously-skip-permissions`, or `--permission-mode bypassPermissions`. A `FORGECTL_LAUNCH_NO_DANGER` value that is neither empty nor a recognized boolean MUST count as on, with a warning on stderr.

#### Scenario: Unreadable environment value
- **WHEN** `allow_danger = true` and `FORGECTL_LAUNCH_NO_DANGER=maybe`
- **THEN** the argv omits `--allow-dangerously-skip-permissions`
- **AND** stderr warns that the value was read as on

#### Scenario: Bypass flag typed under the switch
- **WHEN** the operator runs `forgectl launch --no-danger -- --dangerously-skip-permissions "task"`
- **THEN** the launch is refused and no harness starts
