# agent-contract Specification

## Purpose
The agent contract makes every forgectl verb drivable without a TTY: honest exit codes from one table, a stable `--json` stdout and stderr shape, stream discipline, and no interaction when no person is present.

## Requirements

### Requirement: No interaction without a terminal
A verb MUST NOT open a picker, prompt, or confirmation unless stdin and stdout are both terminals. When a choice would be needed and no terminal is present, the verb SHALL print the candidate set to stdout, one per line, and exit non-zero without acting on any candidate. One exception: `projects pick`, whose stdout is a path, SHALL use stderr in place of stdout for its picker and candidates.

#### Scenario: Picker verb run from a pipe
- **WHEN** `forgectl pr pick` finds two open PRs and stdout is not a terminal
- **THEN** both candidates are written to stdout, one per line
- **AND** the command exits 1 with an error saying a selection is required, and no review is started

### Requirement: Bare invocation never succeeds silently off a terminal
Bare `forgectl` SHALL open the hub only when stdin and stdout are terminals. Off a terminal it MUST print the usage text to stderr and exit non-zero, so a script never reads silence as success. Under `TERM=dumb` it MUST refuse to draw, point at `forgectl menu`, and exit 2.

#### Scenario: Bare invoke from a script
- **WHEN** `forgectl` runs with no arguments and stdout is a pipe
- **THEN** usage is written to stderr and the exit status is non-zero

#### Scenario: Bare invoke on a dumb terminal
- **WHEN** `forgectl` runs with no arguments on a TTY with `TERM=dumb`
- **THEN** it exits 2 and the message points at `forgectl menu`

### Requirement: One exit-code table
Every verb SHALL map its outcome to one table: 0 ok (including already done and an empty result), 1 failed, 2 usage (nothing attempted, fixable by the caller), 3 unauthorized, 4 refused by a safety rule. Codes 5 and 6 are reserved and MUST NOT be emitted. An error with no class MUST exit 1. Only the codes in "Codes outside the table" MAY appear besides these.

#### Scenario: Unknown flag
- **WHEN** a verb outside the documented exceptions is run with an unknown flag or the wrong number of arguments
- **THEN** it exits 2

#### Scenario: Unknown verb
- **WHEN** `forgectl zzbogus` is run
- **THEN** it exits 2, including when `--help` is also passed

### Requirement: Codes outside the table
Beyond the table, a verb SHALL exit only with: 75 when `desk watch` hits its deadline, `surface send` queues a message or `slot run` gets no slot; 79 when `desk watch --responses ASK-ID` finds the ask withdrawn by its asker; 130 when interrupted or a pick is cancelled; 141 when stdout closes; or a child's code from a pass-through verb (`launch`, `surface _exec`, `docs read`, `k8s`, `desk watch`, `slot run`). Its own errors MUST NOT use 126, 127 or 128 and above, apart from 130 and 141.

#### Scenario: Pass-through child code
- **WHEN** `forgectl k8s logs` runs and kubectl exits 3
- **THEN** forgectl exits 3

#### Scenario: Watched ask withdrawn
- **WHEN** `forgectl desk watch --responses ASK-ID` runs and the ask was withdrawn
- **THEN** forgectl exits 79

#### Scenario: No slot in time
- **WHEN** `forgectl slot run --wait 0 -- true` finds no free slot
- **THEN** forgectl exits 75

### Requirement: Usage exceptions keep exit 1
Where exit 2 already means something else in a verb, usage errors MUST exit 1 instead: `env check`, `k8s`, `resume snapshot` and `surface event`. `resume snapshot` and `surface event` are Claude Code hook verbs and MUST NOT exit 2 for a bad flag, an unresolvable `$HOME`, or an unparseable config.

#### Scenario: Bad flag on a hook verb
- **WHEN** `forgectl resume snapshot --bogus` is run
- **THEN** the exit status is not 2

### Requirement: Cancelled prompt exits 130
Backing out of a forgectl picker or confirm (Esc, Ctrl+C, or No at a Yes/No confirm) SHALL print `cancelled` and exit 130, never 0 and never 1. An abort MUST write `cancelled` to stderr; a No at a confirm writes it to stdout. A cancel MUST NOT be rendered as a styled error.

#### Scenario: Esc at a picker
- **WHEN** the operator presses Esc in the `resume` picker
- **THEN** `cancelled` is written to stderr and the process exits 130

#### Scenario: Esc at the bare hub
- **WHEN** the operator closes the bare `forgectl` hub with Esc
- **THEN** the process exits 0

### Requirement: JSON verdict on stdout keeps its exit code
A `--json` verb that reports a problem as its result SHALL write the full JSON verdict to stdout, exit with its documented non-zero code, and write no error object or human error frame to stderr.

#### Scenario: Doctor finds a failure under --json
- **WHEN** `forgectl doctor --json` finds a failing check
- **THEN** the full report is on stdout, nothing error-shaped is on stderr, and the exit status is 1

### Requirement: JSON failure object on stderr
When a `--json` verb fails before emitting its verdict, stdout MUST stay empty and stderr MUST carry exactly one JSON object on one line, `{"error","code","path"}`, with all three keys present. `code` SHALL be `not_configured` or `unavailable` where the requirement for that code applies, else `usage_error` when nothing was attempted (`unknown_command` when the verb named does not exist), else `failed`; `path` is `""` unless one resolved file is to blame.

#### Scenario: Bad flag with --json
- **WHEN** `forgectl status --json --bogus` is run
- **THEN** stdout is empty and the last line of stderr is one object with `code` `usage_error`
- **AND** the exit status is 2

#### Scenario: Bad flag before --json
- **WHEN** `forgectl status --bogus --json` is run
- **THEN** the failure is still reported as the JSON object, even though parsing stopped before `--json`

#### Scenario: Missing setup found by the verb
- **WHEN** `forgectl surface list --json` runs with no `hc` on `PATH`
- **THEN** the object's `code` is `not_configured` and the exit status is 2

### Requirement: --json as another flag's value does not count
When the token `--json` is consumed as the value of a flag that takes a value, the failure SHALL be reported as human text, not as the JSON object. A `--json` after a `--` terminator MUST NOT count either.

#### Scenario: --json as a host value
- **WHEN** `forgectl projects list --host --json --bogus` is run
- **THEN** the error is the human message, because `--json` is the value of `--host`

### Requirement: --json never changes the exit code
The same failure SHALL exit with the same status with or without `--json`.

#### Scenario: Same failure, both modes
- **WHEN** a verb fails once with `--json` and once without
- **THEN** both runs exit with the same status

### Requirement: Pre-verb failures follow the contract
Failures raised before any verb runs (an unset `$HOME`, a relative `$XDG_CONFIG_HOME`, or a `config.toml` that does not parse or cannot be read) SHALL exit 2, except for the usage-exception verbs. Without `--json` they MUST print one plain `forgectl: <message>` line; when the target verb declares `--json` and it was passed, stderr MUST carry that verb's one failure object instead.

#### Scenario: Unset HOME with --json
- **WHEN** `forgectl status --json` runs with `$HOME` unset
- **THEN** stderr carries one failure object with code `failed`, stdout is empty, and the exit status is 2

### Requirement: Stream discipline and colour
Payload SHALL go to stdout and diagnostics to stderr. Styled output MUST carry no ANSI escapes when stdout is not a terminal or when `NO_COLOR` is set to any non-empty value, and `NO_COLOR` MUST override `CLICOLOR_FORCE`, including for help and error frames.

#### Scenario: Help into a pipe under NO_COLOR
- **WHEN** `NO_COLOR=yes CLICOLOR_FORCE=1 forgectl --help | cat` is run
- **THEN** the output contains no escape sequences

### Requirement: The binary prints its own agent skill
`forgectl --skill` SHALL print the embedded SKILL.md to stdout and exit 0, so an agent's instructions match the binary it runs.

#### Scenario: Print the skill
- **WHEN** `forgectl --skill` is run
- **THEN** stdout is the embedded SKILL.md and the exit status is 0

### Requirement: The binary prints one skill reference by name
`forgectl --skill <reference>` SHALL print one file from the skill's `references/`, named by its file name or by `references/<name>`, and exit 0. An unknown name, a second name, or a name with `--install` MUST exit 2 with nothing on stdout. The unknown-name error MUST list every valid name.

#### Scenario: Print one reference
- **WHEN** `forgectl --skill desk.md` is run
- **THEN** stdout is the embedded `references/desk.md` and the exit status is 0

#### Scenario: Unknown reference
- **WHEN** `forgectl --skill nope.md` is run
- **THEN** the exit status is 2, stdout is empty, and the error names `desk.md`

### Requirement: The binary installs its own agent skill
`forgectl --skill --install <dir>` SHALL write SKILL.md and `references/` into an existing absolute directory. It MUST exit 2 for a relative, missing or empty directory, and for `--install` without `--skill`.

#### Scenario: Install the whole skill
- **WHEN** `forgectl --skill --install /abs/dir` is run and `/abs/dir` exists
- **THEN** `/abs/dir/SKILL.md` and `/abs/dir/references/desk.md` are written and the exit status is 0

#### Scenario: Relative install directory
- **WHEN** `forgectl --skill --install rel/dir` is run
- **THEN** the exit status is 2 and nothing is written

### Requirement: Unknown command under --json
When `--json` is passed and the verb or subverb named does not exist, stderr MUST carry exactly one `{"error","code","path"}` object with `code` `unknown_command` and `path` `""`, and no styled error frame. The exit status MUST equal the one the same call gets without `--json`.

#### Scenario: Unknown top-level verb
- **WHEN** `forgectl zzbogus --json` is run
- **THEN** stderr is one object with `code` `unknown_command` naming `zzbogus`, and the exit status is 2

### Requirement: not_configured for missing setup
Under `--json`, a verb that fails because a required setting is unset or a program it runs is not on `PATH` SHALL report `code` `not_configured`. The exit status MUST be the one the same failure has without this code. `env check` and the `docs` verbs keep their own codes.

#### Scenario: No DSN
- **WHEN** `forgectl sessions last REPO --json` runs with no concordance DSN configured
- **THEN** the object's `code` is `not_configured` and the exit status is 2

#### Scenario: gh is not installed
- **WHEN** `forgectl pr prs --json` runs with no `gh` on `PATH`
- **THEN** the object's `code` is `not_configured` and the exit status is 1

### Requirement: unavailable for a service that did not answer
Under `--json`, a verb that fails because a configured service did not answer SHALL report `code` `unavailable` and MUST NOT use the reserved exit 5. A service that answered with a refusal (a rejected credential, a rate limit) and a failure with mixed causes MUST report `failed`.

#### Scenario: Database down
- **WHEN** `forgectl sessions last REPO --json` runs and the configured database refuses the connection
- **THEN** the object's `code` is `unavailable` and the exit status is 1

#### Scenario: gh is not signed in
- **WHEN** `forgectl pr prs --json` runs and every query fails because `gh` is not signed in
- **THEN** the object's `code` is `failed` and the exit status is 1
