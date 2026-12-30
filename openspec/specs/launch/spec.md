# launch Specification

## Purpose
`forgectl launch` resolves a per-project posture from the `[launch]` section of config.toml and execs Claude Code, Codex CLI, or Pi in place with that posture applied.

## Requirements

### Requirement: Exec the harness in place
A bare `forgectl launch` or `forgectl launch <args>` MUST resolve the profile and replace the forgectl process with the configured harness, with no interactive prompt, so the TTY, signals, and the harness exit code pass through untouched.

#### Scenario: Bare launch drops into the resolved profile
- **WHEN** the operator runs `forgectl launch` in a directory
- **THEN** forgectl execs the configured harness with the resolved posture
- **AND** no picker or prompt is shown first

### Requirement: Longest-prefix profile resolution
The launch profile SHALL be `[launch.defaults]` merged with the `[[launch.project]]` whose `match` (with `~` expanded) is the longest path prefix of the physical working directory. Scalars set on the project win, `env` maps merge with the project winning on collisions, and `add_dir` lists concatenate without duplicates. With no match, defaults apply alone. A `match` that is neither absolute nor `~`-relative never matches: a launch SHALL warn naming it, and `launch doctor` MUST fail naming it.

#### Scenario: Nested project blocks
- **WHEN** blocks match both `~/Projects` and `~/Projects/minute` and the cwd is inside `~/Projects/minute`
- **THEN** the `~/Projects/minute` block is merged over the defaults

#### Scenario: No block matches
- **WHEN** no `[[launch.project]]` match is a prefix of the cwd
- **THEN** the profile is `[launch.defaults]` alone

### Requirement: Effort resolves last against the final model
Effort MUST come from the matched project block if set, else `[launch.defaults]`, else derived from the final model (`sonnet` to `high`, `opus` and `fable` to `medium`, with a `[1m]` suffix ignored). Any other model emits no `--effort` flag. An effort outside `low`, `medium`, `high`, `xhigh`, `max` MUST be refused before anything launches.

#### Scenario: Project overrides only the model
- **WHEN** a project block sets `model = "sonnet"` and no layer sets `effort`
- **THEN** the claude argv carries `--effort high`

#### Scenario: Unmapped model
- **WHEN** the resolved model is `haiku` or `opusplan` and no effort is configured
- **THEN** no `--effort` flag is emitted

#### Scenario: Invalid effort
- **WHEN** a profile sets `effort = "huge"`
- **THEN** launch refuses and nothing is executed

### Requirement: Non-writing default posture
With no configuration, a Claude launch SHALL start with `--permission-mode plan` and a Codex launch SHALL start with `--sandbox read-only`. A `permission_mode` outside `plan`, `default`, `manual`, `acceptEdits`, `auto`, `dontAsk`, `bypassPermissions` MUST be refused.

#### Scenario: Default Claude posture
- **WHEN** a Claude launch runs with an empty `[launch]` section
- **THEN** the argv carries `--permission-mode plan`

#### Scenario: Unknown permission mode
- **WHEN** `permission_mode = "yolo"` is configured
- **THEN** the launch is refused before exec

### Requirement: Injected posture first, operator args last
forgectl MUST place its injected flags before the operator's arguments so an operator flag such as `--model` wins under last-flag-wins, and MUST emit every `--add-dir` ahead of a closing flag so a trailing prompt is never consumed as a directory.

#### Scenario: Operator overrides the model
- **WHEN** the operator runs `forgectl launch --model sonnet` against a profile with `model = "opus"`
- **THEN** the argv carries the profile's `--model opus` before the operator's `--model sonnet`

#### Scenario: Prompt after add-dir
- **WHEN** a profile sets `add_dir` and the operator passes a prompt
- **THEN** the prompt reaches claude as a prompt, not as another directory

### Requirement: Byte-clean passthrough for subcommands, help, and version
When the first argument (after an optional leading `--`) is a Claude subcommand (such as `mcp`, `doctor`, `update`), `-v`, or `--version`, or is `-h` or `--help` after a leading `--`, and print mode is not selected, forgectl MUST run claude with no injected flags and no banner, while still applying the profile environment. `forgectl launch --help` SHALL print forgectl's own help.

#### Scenario: Claude subcommand
- **WHEN** the operator runs `forgectl launch mcp list`
- **THEN** claude receives exactly `mcp list` with no permission mode, model, or banner

#### Scenario: Claude help through the separator
- **WHEN** the operator runs `forgectl launch -- --help`
- **THEN** claude's help is shown, not forgectl's

### Requirement: Print mode keeps only the permission mode
When `-p`/`--print` appears in flag position before claude's own `--`, or `--output-format` appears with stdout not a terminal, forgectl SHALL inject only the profile's `--permission-mode`: no model, effort, `--add-dir`, `--allow-dangerously-skip-permissions`, or banner.

#### Scenario: Print-mode launch
- **WHEN** the operator runs `forgectl launch -p "summarize"`
- **THEN** the argv carries `--permission-mode` and the prompt, and no `--model` or `--add-dir`

### Requirement: Unattended runs never reach bypass
When stdout is not a terminal, every session-starting posture (bare, builder, `agents` with injection, and `resume`) MUST withhold `--allow-dangerously-skip-permissions` even when `allow_danger` is set, while keeping the rest of the posture.

#### Scenario: Piped launch
- **WHEN** `allow_danger = true` and the operator runs `forgectl launch -- "task" | tee log`
- **THEN** the argv omits `--allow-dangerously-skip-permissions`
- **AND** keeps `--permission-mode`, `--model`, and `--add-dir`

### Requirement: Launch-owned leading tokens
A single leading `--` MUST be consumed by forgectl for every harness, so launch verbs such as `which` or `doctor` after it reach the harness as arguments and the harness never sees the separator. A leading `--here` MUST be consumed as forgectl's own flag and never reach the harness.

#### Scenario: Prompt named like a verb
- **WHEN** the operator runs `forgectl launch -- doctor`
- **THEN** claude's `doctor` subcommand runs, not `forgectl launch doctor`

### Requirement: Start Claude at the settings root
For postures that start a Claude session, when the cwd has no `.claude/settings.json` or `.claude/settings.local.json` and the nearest ancestor holding a `.git` entry has one, forgectl SHALL start claude at that root, print one stderr line naming both directories, and set `PWD`. It MUST NOT move for `--here`, passthroughs, Codex, Pi, continue or resume flags, or a root whose `.claude` is the user config directory.

#### Scenario: Launch from a subfolder
- **WHEN** the operator launches from `repo/pkg` and only `repo/.claude/settings.json` exists
- **THEN** claude starts in `repo` and stderr names the move

#### Scenario: Continuing a session stays put
- **WHEN** the arguments carry `--continue`
- **THEN** claude starts in the current directory

### Requirement: Binary selection order
forgectl SHALL choose the harness binary from the environment override (`FORGECTL_CLAUDE_BIN`, `FORGECTL_CODEX_BIN`, `FORGECTL_PI_BIN`, `FORGECTL_AGY_BIN`), then the config path (`binary_path`, `codex_binary_path`, `pi_binary_path`, `agy_binary_path`), then the name on `PATH`.

#### Scenario: Environment override wins
- **WHEN** both `FORGECTL_CLAUDE_BIN` and `binary_path` are set
- **THEN** forgectl execs the `FORGECTL_CLAUDE_BIN` binary

#### Scenario: Antigravity environment override wins
- **WHEN** both `FORGECTL_AGY_BIN` and `agy_binary_path` are set
- **THEN** forgectl execs the `FORGECTL_AGY_BIN` binary

### Requirement: launch which shows names, never values
`forgectl launch which` (alias `config`) MUST report the resolved profile, the environment variable names it sets, and an injected-keys row naming variables forgectl adds or removes (removals prefixed `-`), without printing any environment value. `--json` SHALL carry the same as `injected_env_keys`, plus `run_directory` for Claude.

#### Scenario: Proxy profile injected
- **WHEN** `[proxy] launch_profile` is set and the operator runs `forgectl launch which --json`
- **THEN** `injected_env_keys` lists proxy variable names
- **AND** no proxy value appears in the output

### Requirement: Unknown launch keys are named
A key under `[launch]` that forgectl does not read MUST NOT pass silently. `forgectl launch` and `forgectl launch which` (with or without `--json`) SHALL name each such key on stderr and still run, and `forgectl launch doctor` MUST report a failing `config` check naming the keys and exit non-zero.

#### Scenario: Misspelled allow_danger
- **WHEN** `[launch.defaults]` sets `allow_dangr = false` and the operator runs `forgectl launch doctor`
- **THEN** a failing check names `launch.defaults.allow_dangr`
- **AND** doctor exits non-zero

### Requirement: Claude workers classify every shell command
Every claude worker's `--settings` MUST carry `autoMode.classifyAllShell: true`, so an `auto` worker sends every shell command to Claude Code's classifier, including one an allow rule matches.

#### Scenario: Worker settings carry the classifier key
- **WHEN** forgectl builds a claude worker's launch
- **THEN** its `--settings` carry `autoMode.classifyAllShell: true`

### Requirement: Worker posture caps
A coordinator worker MUST take its posture from `[launch.worker]` or built-in worker values (`auto`, `workspace-write`, `on-request`), taking the stricter of that and a matched project block. Setting `dontAsk`, `bypassPermissions`, `danger-full-access`, `never`, or an unranked value in `[launch.worker]` MUST refuse the launch. `auto` SHALL be the built-in claude worker value.

#### Scenario: Worker opts into auto
- **WHEN** `[launch.worker] permission_mode = "auto"` and no project block sets a mode
- **THEN** the worker starts in `auto`

#### Scenario: Worker bypass refused
- **WHEN** `[launch.worker] permission_mode = "bypassPermissions"`
- **THEN** the worker launch is refused

#### Scenario: Built-in worker runs in auto
- **WHEN** `[launch.worker]` sets no permission mode and no project block sets a mode
- **THEN** the worker starts in `auto`
- **AND** its `--settings` carry `autoMode.classifyAllShell: true`

#### Scenario: Operator keeps prompts
- **WHEN** `[launch.worker] permission_mode = "acceptEdits"`
- **THEN** the worker starts in `acceptEdits`

### Requirement: Opt-in local launch statistics
forgectl MUST record launches only when `[launch] usage_stats = true`. When on, it SHALL append one JSONL row per exec attempt to `${XDG_STATE_HOME:-~/.local/state}/forgectl/launch-usage.jsonl` with exactly `schema_version`, `ts`, `event`, `harness`, `model`, `session_mode`, and `posture`, and MUST NOT send it anywhere. `forgectl launch stats [days] [--json]` reads it back as an aggregate.

#### Scenario: Collection off by default
- **WHEN** `usage_stats` is unset
- **THEN** no row is written on launch

#### Scenario: Recorded row carries no context
- **WHEN** collection is on and a launch execs claude
- **THEN** the appended row holds only the seven named fields, with no directory, prompt, or argument

### Requirement: Worker settings file merges into a claude worker's settings
When `[launch.worker] settings` names a file (absolute, or `~/`-relative), a claude worker launch MUST read it as JSON and merge it into the worker's `--settings` document. A key forgectl already sets SHALL keep forgectl's value, and deny rules SHALL be the union of both lists. Codex and pi workers MUST NOT read the file.

#### Scenario: Plugin turned off for workers
- **WHEN** the file is `{"enabledPlugins": {"artificer-voice@workbench": false}}`
- **THEN** a claude worker's `--settings` carries that entry beside forgectl's own keys

#### Scenario: No file
- **WHEN** `[launch.worker] settings` is unset
- **THEN** the worker's `--settings` is unchanged

### Requirement: Worker settings file can only remove
The file MUST only carry `enabledPlugins` with `false` values, `skillOverrides` with `off` only, `outputStyle`, and `permissions.deny` rules shaped `Tool`, `Tool(specifier)` or `mcp__…`. Any other key or value, a missing or unreadable file, or a file over 64 KiB MUST refuse the launch.

#### Scenario: Widening file refused
- **WHEN** the file carries `permissions.allow` or `enabledPlugins` with `true`
- **THEN** the worker launch is refused

### Requirement: launch which shows the worker settings file
`forgectl launch which` and `forgectl config` SHALL show the configured file under the worker row, and `--json` SHALL carry it as `worker.settings`. A file the launch would refuse MUST be reported in `worker.refused`.

#### Scenario: Refused file reported
- **WHEN** the file carries `hooks`
- **THEN** `forgectl launch which --json` reports `worker.refused` naming `[launch.worker] settings`

### Requirement: Worker tools list limits a claude worker's built-in tools
When `[launch.worker] tools` is set, a claude worker launch MUST pass `--tools` with the listed names joined by commas, duplicates dropped. When it is unset, the launch MUST NOT pass `--tools`. Codex and pi workers MUST ignore the list.

#### Scenario: Core tools only
- **WHEN** `tools = ["Bash", "Read"]`
- **THEN** a claude worker's argv carries `--tools Bash,Read`

#### Scenario: No list
- **WHEN** `[launch.worker] tools` is unset
- **THEN** a claude worker's argv carries no `--tools`

### Requirement: Worker tools list refuses names Claude Code would drop
Each entry MUST be a capitalized identifier (letters and digits, starting with an uppercase letter). An entry of any other shape, an empty list, or the value `default` MUST refuse the launch.

#### Scenario: Lowercase name refused
- **WHEN** `tools = ["read"]`
- **THEN** the worker launch is refused

#### Scenario: Empty list refused
- **WHEN** `tools = []`
- **THEN** the worker launch is refused

### Requirement: launch which shows the worker tools list
`forgectl launch which` and `forgectl config` SHALL show the configured list under the worker row, and `--json` SHALL carry it as `worker.tools`. A list the launch would refuse MUST be reported in `worker.refused`.

#### Scenario: Refused list reported
- **WHEN** `tools = ["read"]`
- **THEN** `forgectl launch which --json` reports `worker.refused` naming `[launch.worker] tools`

### Requirement: Claude workers turn off question auto-open
A claude worker launch MUST set `FAMILIAR_QUESTION_AUTO_OPEN=0` in the harness environment, overriding an inherited value and the profile's env, because another agent types into a worker's pane. A launch that is not a worker, and a codex or pi worker, MUST NOT add the variable.

#### Scenario: Claude worker
- **WHEN** a claude worker launches with `FAMILIAR_QUESTION_AUTO_OPEN=1` inherited and in the profile's env
- **THEN** its environment carries exactly `FAMILIAR_QUESTION_AUTO_OPEN=0`

#### Scenario: Person-facing launch
- **WHEN** `forgectl launch` starts claude for a person
- **THEN** forgectl adds no `FAMILIAR_QUESTION_AUTO_OPEN`

### Requirement: Match symlinks resolve outside repositories only
A `[[launch.project]]` `match` written through a symlink SHALL resolve to its target when the symlink lies outside every git worktree. A `match` that goes through a symlink whose parent directory lies inside a git worktree MUST NOT apply. A `match` that cannot be resolved SHALL be compared as written, with a warning. The working directory SHALL be compared physically.

#### Scenario: Symlink above a repository
- **WHEN** `~/src` is a symlink to `/Volumes/x/src`, outside any git worktree, and a block matches `~/src/foo`
- **THEN** the block applies in `/Volumes/x/src/foo` and below

#### Scenario: Symlink committed inside a repository
- **WHEN** the repository `~/src/foo` commits `scratch -> ..` and a block with `allow_danger` matches `~/src/foo/scratch`
- **THEN** the block does not apply anywhere in `~/src/foo`

### Requirement: A refused match symlink warns only where its block would apply
When a `match` is refused for a symlink inside a git worktree, forgectl SHALL warn naming that symlink if following it would have put the working directory under the block, or if the followed path cannot be resolved. Forgectl MUST NOT warn about it otherwise.

#### Scenario: Launch the block would have covered
- **WHEN** the repository `~/src/foo` commits `scratch -> ..`, a block matches `~/src/foo/scratch`, and the launch runs from `~/src/foo`
- **THEN** a warning names `~/src/foo/scratch` as a symlink inside a git worktree

#### Scenario: Launch the block could not cover
- **WHEN** the same block is configured and the launch runs from `~/other`, which is not under `~/src`
- **THEN** no warning names `~/src/foo/scratch`

### Requirement: Per-launch switch turns allow_danger off
`forgectl launch` MUST accept a leading forgectl-owned `--no-danger` flag, `forgectl resume` and `forgectl surface launch` MUST accept a `--no-danger` flag, and all three MUST read `FORGECTL_LAUNCH_NO_DANGER`, as a switch that withholds `--allow-dangerously-skip-permissions` from every posture of that launch, whatever `allow_danger` says.

#### Scenario: Config on, switch on
- **WHEN** `allow_danger = true` and the operator runs `forgectl launch --no-danger` on a terminal
- **THEN** the argv omits `--allow-dangerously-skip-permissions`
- **AND** keeps `--permission-mode` and the rest of the posture

#### Scenario: Resume keeping a bypass mode
- **WHEN** `allow_danger = true`, the session's transcript last recorded `bypassPermissions`, and the operator runs `forgectl resume --no-danger --keep-permission-mode <id>` on a terminal
- **THEN** the argv omits `--allow-dangerously-skip-permissions`
- **AND** resumes in the posture's own permission mode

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

### Requirement: Claude workers turn off prompt suggestions
A claude worker launch MUST set `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false` in the harness environment, overriding the profile's env, because a suggestion in the input box reads as typed text and `surface brief` refuses the worker. A launch that is not a worker, and a codex or pi worker, MUST NOT add the variable.

#### Scenario: Claude worker
- **WHEN** a claude worker launches with `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=true` in the profile's env
- **THEN** its environment carries exactly `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false`

#### Scenario: Person-facing launch
- **WHEN** `forgectl launch` starts claude for a person
- **THEN** forgectl adds no `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION`

### Requirement: launch which shows refused matches
`forgectl launch which` SHALL show each `[[launch.project]]` block that would have applied in the current directory but was refused for a symlink inside a git worktree, and each refused block whose followed path cannot be resolved. `--json` SHALL list them as `refused_matches`, each with the configured `match`, the `symlink`, and the `worktree`, or an `error` when the worktree check failed. The key MUST be absent when no block was refused.

#### Scenario: Refused block
- **WHEN** the repository `~/src/foo` commits `scratch -> ..`, a block matches `~/src/foo/scratch`, and the operator runs `forgectl launch which --json` in `~/src/foo`
- **THEN** `refused_matches` holds one entry naming the match, the symlink and the worktree

#### Scenario: Block that could not apply here
- **WHEN** the same block is configured and the command runs outside `~/src`
- **THEN** the document has no `refused_matches` key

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
The binary SHALL be `bin` (absolute, or starting with `~/`), else the harness name on `PATH`. A launch MUST be refused when the config file that declares the harness is owned by someone other than the operator or root, or is writable by group or other, whether or not `bin` is set, and forgectl MUST NOT rewrite such a file.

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

### Requirement: Built-in Antigravity harness
`agy` SHALL be a built-in harness requiring no `[launch.harnesses.agy]` declaration. Session and argument postures SHALL emit `--add-dir` per directory, mode flags (`plan`, `acceptEdits`, `auto`, `default`/`manual`/empty with `--sandbox`, or `bypassPermissions` with `--dangerously-skip-permissions` and no `--sandbox`), optional `--model` and `--effort`, then operator arguments, and banner to stderr.

#### Scenario: Default auto posture on agy
- **WHEN** `permission_mode = "auto"` and the operator runs `forgectl launch --harness agy`
- **THEN** forgectl execs `agy` with `--sandbox --mode auto` and drops any Claude default model

#### Scenario: Bypass mode omits sandbox on agy
- **WHEN** `permission_mode = "bypassPermissions"` on an `agy` launch
- **THEN** the argv carries `--dangerously-skip-permissions` and omits `--sandbox`

### Requirement: Antigravity skip-permissions posture
`[launch.defaults]` and `[[launch.project]]` SHALL accept `agy_skip_permissions` (boolean, default `false`), and `forgectl launch` SHALL accept leading `--agy-skip-permissions` unless config sets `agy_skip_permissions = false` (refused on workers and handoffs). When active with `allow_danger` on a terminal, interactive `agy` postures SHALL emit `--dangerously-skip-permissions` instead of `--sandbox` while keeping `--mode`, and withhold it under `--no-danger`, non-TTY stdout, or print mode.

#### Scenario: agy_skip_permissions preserves mode for Shift+Tab cycling
- **WHEN** `permission_mode = "auto"`, `allow_danger = true`, and `agy_skip_permissions = true` (or `--agy-skip-permissions` is passed with no explicit `agy_skip_permissions = false` in config) on a terminal
- **THEN** the argv carries `--dangerously-skip-permissions --mode auto` and omits `--sandbox`

#### Scenario: Explicit agy_skip_permissions false in config wins over CLI flag
- **WHEN** a profile sets `agy_skip_permissions = false` and the operator runs `forgectl launch --harness agy --agy-skip-permissions` on a terminal
- **THEN** the argv carries `--sandbox` instead of `--dangerously-skip-permissions`

#### Scenario: agy_skip_permissions withheld under no-danger, non-TTY, and print mode
- **WHEN** `agy_skip_permissions = true` (or `--agy-skip-permissions` is passed) and the launch runs with `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER=1`, `allow_danger = false`, non-terminal stdout, or `-p`
- **THEN** the argv carries `--sandbox` and omits `--dangerously-skip-permissions`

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

### Requirement: Launch profile injection
When `[proxy] launch_profile` names a profile, `launch`, `resume`, `surface launch`, and the `pr` reviewer MUST inject that profile into the harness environment: set fields in both spellings, omitted fields removed. A launch profile's own `env` SHALL override the injected values, and a proxy variable it sets in only one spelling SHALL replace both injected spellings.

#### Scenario: Stale shell value
- **WHEN** the shell exports `ALL_PROXY` and the launch profile omits `all_proxy`
- **THEN** the harness starts without `ALL_PROXY` or `all_proxy`

#### Scenario: Profile env overrides one spelling
- **WHEN** the launch profile injects `https_proxy` and `[launch.defaults] env` sets `HTTPS_PROXY`
- **THEN** the harness starts with both `HTTPS_PROXY` and `https_proxy` set to the `env` value

### Requirement: Launch profile refusals exit 2
A launch MUST refuse with exit 2, before anything is written to disk, when `launch_profile` names no configured profile, names one that sets no values, sets a proxy with no `no_proxy`, or carries `user:pass@` credentials in a proxy URL. The error MUST NOT print the value.

#### Scenario: Missing no_proxy
- **WHEN** the launch profile sets `https_proxy` but no `no_proxy`
- **THEN** `forgectl launch` exits 2 and tells the operator to add `no_proxy` with `localhost` and `127.0.0.1`

#### Scenario: Credentials in URL
- **WHEN** the launch profile sets `http_proxy = "http://u:p@proxy:8080"`
- **THEN** the launch exits 2 without showing the URL

### Requirement: Proxy values stay off display surfaces
Proxy values MUST NOT be logged or rendered by any forgectl display surface: `forgectl config` redacts them, and `launch which` shows only variable names.

#### Scenario: Inspect a launch
- **WHEN** a launch profile is in effect and the operator runs `forgectl launch which`
- **THEN** the injected proxy variable names appear and none of their values do

### Requirement: Opt-in session telemetry
When `[bench] telemetry = true`, sessions started by `launch`, `resume`, `surface launch` and the `pr` reviewer SHALL receive `CLAUDE_CODE_ENABLE_TELEMETRY=1`, `OTEL_EXPORTER_OTLP_ENDPOINT` and `OTEL_EXPORTER_OTLP_PROTOCOL` (defaults `http://localhost:16317` and `grpc`, overridable in `[bench]`), `OTEL_METRICS_EXPORTER=otlp`, `OTEL_LOGS_EXPORTER=otlp` and `OTEL_METRICS_INCLUDE_SESSION_ID=true`. With telemetry off (the default) none of them MUST be injected.

#### Scenario: Telemetry off
- **WHEN** `[bench] telemetry` is unset and a session is launched
- **THEN** no OTLP variable is injected into its environment

#### Scenario: Telemetry on
- **WHEN** `[bench] telemetry = true` and `forgectl launch` starts a session
- **THEN** the session's environment holds the six telemetry variables

### Requirement: Launch profile overrides injected telemetry
A launch profile's own `env` value SHALL take precedence over an injected telemetry default for the same variable, and `forgectl launch which` MUST name the injected variables without showing their values.

#### Scenario: Profile sets the endpoint
- **WHEN** telemetry is on and the launch profile sets `OTEL_EXPORTER_OTLP_ENDPOINT`
- **THEN** the launched session uses the profile's value
