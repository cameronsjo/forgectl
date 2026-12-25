## MODIFIED Requirements

### Requirement: Binary selection order
forgectl SHALL choose the harness binary from the environment override (`FORGECTL_CLAUDE_BIN`, `FORGECTL_CODEX_BIN`, `FORGECTL_PI_BIN`, `FORGECTL_AGY_BIN`), then the config path (`binary_path`, `codex_binary_path`, `pi_binary_path`, `agy_binary_path`), then the name on `PATH`.

#### Scenario: Environment override wins
- **WHEN** both `FORGECTL_CLAUDE_BIN` and `binary_path` are set
- **THEN** forgectl execs the `FORGECTL_CLAUDE_BIN` binary

#### Scenario: Antigravity environment override wins
- **WHEN** both `FORGECTL_AGY_BIN` and `agy_binary_path` are set
- **THEN** forgectl execs the `FORGECTL_AGY_BIN` binary

### Requirement: Declared harnesses
A `[launch.harnesses.<name>]` table SHALL declare a harness that `harness = "<name>"` selects in `[launch.defaults]` or a `[[launch.project]]` block. A name MUST be 1-32 of `a-z 0-9 -`, starting with a letter or digit, and not `claude`, `codex`, `pi` or `agy`. A launch whose harness is neither built in nor declared, or whose table is invalid, MUST be refused before anything starts, and `launch doctor` MUST fail naming every invalid table.

#### Scenario: Project selects a declared harness
- **WHEN** `[launch.harnesses.mycli]` is declared, a project block sets `harness = "mycli"`, and the operator runs `forgectl launch` there
- **THEN** forgectl execs `mycli` with the profile's posture

#### Scenario: Undeclared name
- **WHEN** a profile sets `harness = "mycli"` and no table declares it
- **THEN** the launch is refused naming `[launch.harnesses]`

#### Scenario: Built-in name redeclared
- **WHEN** config.toml holds `[launch.harnesses.claude]` and the profile's harness is `claude`
- **THEN** the launch is refused

## ADDED Requirements

### Requirement: Built-in Antigravity harness
`agy` SHALL be a built-in harness requiring no `[launch.harnesses.agy]` declaration. Session and argument postures SHALL emit `--add-dir` per directory, mode flags (`plan`, `acceptEdits`, `auto`, `default`/`manual`/empty with `--sandbox`, or `bypassPermissions` with `--dangerously-skip-permissions` and no `--sandbox`), optional `--model` and `--effort`, then operator arguments, and banner to stderr.

#### Scenario: Default auto posture on agy
- **WHEN** `permission_mode = "auto"` and the operator runs `forgectl launch --harness agy`
- **THEN** forgectl execs `agy` with `--sandbox --mode auto` and drops any Claude default model

#### Scenario: Bypass mode omits sandbox on agy
- **WHEN** `permission_mode = "bypassPermissions"` on an `agy` launch
- **THEN** the argv carries `--dangerously-skip-permissions` and omits `--sandbox`

### Requirement: Antigravity print and passthrough postures
Print mode (`-p`, `--print`, `--prompt` in flag position before `--`) SHALL emit only mode flags and operator arguments with no banner. Administrative subcommands and `-h`/`--help`/`-v`/`--version` at `args[0]` (when not print mode) SHALL pass through byte-clean with no banner.

#### Scenario: Subcommand passthrough on agy
- **WHEN** the operator runs `forgectl launch --harness agy mcp list`
- **THEN** `agy` receives exactly `mcp list` with no posture flags or banner

#### Scenario: Print mode on agy
- **WHEN** the operator runs `forgectl launch --harness agy -p summarize` under `auto`
- **THEN** `agy` receives `--sandbox --mode auto -p summarize` with no banner

### Requirement: Antigravity validation and worker refusal
`agy` profiles MUST refuse `permission_mode = "dontAsk"` and Claude shorthand model aliases (`opus`, `sonnet`, `haiku`, `fable`, `opusplan`, with `[1m]` stripped). Coordinator workers and handoffs MUST be refused for `agy`.

#### Scenario: Invalid mode and Claude alias refused on agy
- **WHEN** an `agy` profile sets `permission_mode = "dontAsk"` or `model = "opus"`
- **THEN** the launch is refused before binary resolution

### Requirement: Leading harness override flag
`forgectl launch` SHALL accept leading `--harness <name>` (or `--harness=<name>`) before `--` or the first harness token, and `forgectl launch which` SHALL accept `--harness <name>`.

#### Scenario: Launch overrides harness
- **WHEN** defaults select `claude` with `model = "opus"` and the operator runs `forgectl launch --harness agy`
- **THEN** forgectl launches `agy` without the Claude default model

### Requirement: Interactive yolo bypass flag
`forgectl launch` SHALL accept leading `--yolo` to elevate an interactive launch to full bypass (`claude`/`agy` → `bypassPermissions`, `codex` → `danger-full-access` and `never`, `pi` → unchanged, declared harness → `bypassPermissions` validated against `permission_modes`). `--yolo` MUST fail closed before binary resolution under `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, workers, or handoffs.

#### Scenario: Yolo launch on agy
- **WHEN** `allow_danger = true` and the operator runs `forgectl launch --harness agy --yolo`
- **THEN** `agy` receives `--dangerously-skip-permissions` with no `--sandbox`

#### Scenario: Yolo refused under no-danger or allow_danger false
- **WHEN** the operator runs `forgectl launch --no-danger --harness agy --yolo`, or the profile sets `allow_danger = false`
- **THEN** the launch is refused with `ErrNoDanger` before binary resolution
