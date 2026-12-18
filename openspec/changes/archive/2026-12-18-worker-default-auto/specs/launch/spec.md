## MODIFIED Requirements

### Requirement: Worker posture caps
A coordinator worker MUST take its posture from `[launch.worker]` or built-in worker values (`auto`, `workspace-write`, `on-request`), taking the stricter of that and a matched project block. Setting `dontAsk`, `bypassPermissions`, `danger-full-access`, `never`, or an unranked value in `[launch.worker]` MUST refuse the launch. `auto` SHALL be the built-in claude worker value. Every claude worker's `--settings` MUST carry `autoMode.classifyAllShell: true`, so an `auto` worker sends every shell command to Claude Code's classifier, including one an allow rule matches.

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
