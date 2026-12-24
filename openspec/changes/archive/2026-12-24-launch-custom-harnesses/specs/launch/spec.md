## ADDED Requirements

### Requirement: Declared harnesses
A `[launch.harnesses.<name>]` table SHALL declare a harness that `harness = "<name>"` selects in `[launch.defaults]` or a `[[launch.project]]` block. A name MUST be 1-32 of `a-z 0-9 -`, starting with a letter or digit, and not `claude`, `codex` or `pi`. A launch whose harness is neither built in nor declared, or whose table is invalid, MUST be refused before anything starts, and `launch doctor` MUST fail naming every invalid table.

#### Scenario: Project selects a declared harness
- **WHEN** `[launch.harnesses.agy]` is declared, a project block sets `harness = "agy"`, and the operator runs `forgectl launch` there
- **THEN** forgectl execs `agy` with the profile's posture

#### Scenario: Undeclared name
- **WHEN** a profile sets `harness = "agy"` and no table declares it
- **THEN** the launch is refused naming `[launch.harnesses]`

#### Scenario: Built-in name redeclared
- **WHEN** config.toml holds `[launch.harnesses.claude]` and the profile's harness is `claude`
- **THEN** the launch is refused

### Requirement: Declared harness arguments
forgectl SHALL build a declared harness's arguments in this order: `default_args`, `add_dir_args` once per directory, the profile mode's `permission_modes` entry, `model_args`, `effort_args`, then the operator's arguments. `{value}` in the three templates SHALL be replaced by the profile's value, and a field with no value or no template MUST add nothing. Effort MUST NOT be derived from the model for a declared harness.

#### Scenario: Mapped posture
- **WHEN** `agy` maps `model_args = ["--model", "{value}"]` and `permission_modes.plan = ["--mode", "plan"]`, the profile sets `model = "x"`, and the operator runs `forgectl launch -- "task"`
- **THEN** the argv is `--mode plan --model x task`

### Requirement: Declared harness modes fail closed
`permission_modes` SHALL be keyed by forgectl's permission mode names. When the profile's mode has no entry, or there is no table, the launch MUST be refused; an empty list SHALL pass nothing.

#### Scenario: Unmapped mode
- **WHEN** `agy` maps only `auto` and the profile's mode is `plan`
- **THEN** the launch is refused naming `plan`

### Requirement: Declared harness bypass is only a mode
`allow_danger` MUST add nothing to a declared harness. `--dangerously-skip-permissions`, `--allow-dangerously-skip-permissions` and `--permission-mode bypassPermissions` and the arguments declared for `bypassPermissions` MUST be refused anywhere in the table but `permission_modes.bypassPermissions`. `--no-danger` MUST refuse a declared harness whose profile mode is `bypassPermissions`, and operator arguments that hold any of them.

#### Scenario: Bypass flag in default_args
- **WHEN** `default_args` holds `--dangerously-skip-permissions`
- **THEN** the launch is refused

### Requirement: Declared harness print and passthrough
When the first argument is listed in `passthrough_subcommands`, or is `--help`, `-h` or `--version` with no print flag, forgectl MUST run the declared harness with exactly the operator's arguments and no banner. When an argument before `--` names one of `print_flags`, forgectl SHALL add only `default_args` and the mode's arguments, with no banner.

#### Scenario: Administrative subcommand
- **WHEN** `passthrough_subcommands = ["mcp"]` and the operator runs `forgectl launch mcp list`
- **THEN** the harness receives exactly `mcp list`

#### Scenario: Print flag
- **WHEN** `print_flags = ["-p"]` and the operator runs `forgectl launch -p hi` under `plan`
- **THEN** the argv is the `plan` arguments, then `-p hi`

### Requirement: Declared harness binary and file trust
The binary SHALL be `bin` (absolute, or starting with `~/`), else the harness name on `PATH`. A launch MUST be refused when the config file that declares the harness is owned by someone other than the operator or root, or is writable by group or other, whether or not `bin` is set, and forgectl MUST NOT rewrite such a file. A legacy `claunch.conf` MUST NOT declare a harness.

#### Scenario: Group-writable config
- **WHEN** config.toml is group-writable and the profile's harness is a declared one with no `bin`
- **THEN** the launch is refused

### Requirement: Declared harnesses take no worker or handoff
A worker launch and a handoff launch MUST be refused for a declared harness.

#### Scenario: Worker on a declared harness
- **WHEN** the profile's harness is `agy` and a coordinator launches a worker
- **THEN** the launch is refused and `launch which` reports the refusal under `worker`

### Requirement: launch which names fields a declared harness is not passed
For a declared harness, `forgectl launch which` SHALL name each set profile field among `model`, `effort`, `permission_mode` and `add_dir` that has no mapping or an empty one, and `--json` SHALL carry them as `unmapped_fields`. The key MUST be absent for a built-in harness or when every field is passed. When a launch would refuse the declared harness, both forms SHALL say why (`refused`).

#### Scenario: Mode with no flag
- **WHEN** a declared harness maps the profile's `plan` to `[]` and the operator runs `forgectl launch which --json`
- **THEN** `unmapped_fields` holds `permission_mode`

### Requirement: Statistics record a declared harness as custom
A launch of a declared harness SHALL be recorded with `harness` set to `custom`, never its name.

#### Scenario: Recorded launch
- **WHEN** collection is on and the operator launches `agy`
- **THEN** the row's `harness` is `custom`
