## ADDED Requirements

### Requirement: Item script as data
`forgectl desk status NAME --json` SHALL keep every field it prints today and add `script_sha256`, `script_utf8` and `script_hidden_runes` for an item whose bytes can be read, and `null` for each otherwise. With `--script` it SHALL also fill `script` with those bytes as text; without it `script` MUST be `null`. The verb MUST stay read-only.

#### Scenario: Waiting item
- **WHEN** an app runs `forgectl desk status 07-fix --json --script` on a waiting item
- **THEN** `script` holds the queued text with its WHAT and WHY lines
- **AND** `script_sha256` equals `item.sha256`
- **AND** nothing in the desk directory is created, moved or written

#### Scenario: Hidden characters
- **WHEN** a waiting item's script holds a U+202E right-to-left override
- **THEN** `script_hidden_runes` is greater than zero

### Requirement: Hash verdict in the item detail
`desk status NAME --json` SHALL add `hash_matches`: for a `waiting`, `held` or `refused` item with a recorded hash, true when freshly read bytes hash to it and false when they do not; `null` in every other state and for an item with no recorded hash.

#### Scenario: Pending bytes changed after queueing
- **WHEN** a waiting item's file is edited after `add` and `desk status NAME --json` runs
- **THEN** the item shows as `refused` with `hash_matches` false
- **AND** the item stays in `pending/` until a writing verb moves it

#### Scenario: Finished item
- **WHEN** `desk status NAME --json` runs on a `done` item
- **THEN** `hash_matches` is `null`

### Requirement: Run output in the item detail
`desk status NAME --json` SHALL add `output`, `output_cut` and `output_utf8`. For a `running`, `lost` or `done` item `output` MUST be the last 64 KiB at most of the item's combined log, cut at a character boundary, with `output_cut` true when the log was longer. In every other state `output` and `output_utf8` MUST be `null` and `output_cut` false.

#### Scenario: Long log
- **WHEN** a finished item's log is 200 KiB
- **THEN** `output` holds its last 64 KiB and `output_cut` is true

#### Scenario: Name already used by an earlier run
- **WHEN** an item was skipped as `name-reused`
- **THEN** `output` is `null`, not the earlier run's log

### Requirement: Record where an item was staged
`desk add` SHALL record the absolute folder it ran in and, when `$CLAUDE_CODE_SESSION_ID` is UUID-shaped, that id; a value that is not absolute, not UUID-shaped, or holds a control, bidi or invisible character MUST be recorded as empty. `desk status NAME --json` SHALL show `staged` with `folder`, `session`, `terminal`, `terminal_core` and `pane`, each `""` when not recorded.

#### Scenario: Staged from a project
- **WHEN** an agent in `/work/app` with `CLAUDE_CODE_SESSION_ID` set runs `desk add`
- **THEN** `desk status NAME --json` shows `staged.folder` `/work/app` and `staged.session` that id
- **AND** the item still starts in the home directory when it runs

### Requirement: Run one item by name
`forgectl desk run NAME --sha SHA256` SHALL make the same claim the dashboard's `y` makes, with the given full sha256 as the approved hash, start the same supervisor, follow the run, and print the result. With `--json` it SHALL print one object with `outcome`, `rc`, `resume` and `detail`, where `detail` is the `desk status NAME --json` object without the script text.

#### Scenario: Run an unchanged item
- **WHEN** an app runs `forgectl desk run 07-fix --sha <item.sha256> --json` with no refused variable in its environment
- **THEN** the item runs once, from the home directory, with the queued bytes
- **AND** stdout holds `outcome` `finished`, `rc` 0, and the log's output in `detail.output`
- **AND** the exit code is 0

### Requirement: Run by name keeps the hash check
`desk run` MUST run nothing unless `--sha` is 64 lowercase hex digits equal to the item's recorded `sha256` and its bytes, read once, still hash to it. A changed item MUST move to `skipped/` as `changed`. Before claiming, a TTY item, an item with no recorded hash, and an item that is not waiting MUST be refused and left where they are; the claim MUST refuse a held item, a kind mismatch and a taken name the same way.

#### Scenario: Hash shown is not the queued hash
- **WHEN** `--sha` names 64 hex digits that are not the item's recorded hash
- **THEN** nothing runs, the item stays waiting, `outcome` is `wrong_sha`, and the exit code is 1

#### Scenario: Bytes changed since queueing
- **WHEN** the item's file was edited after `add` and `desk run` names its recorded hash
- **THEN** nothing runs, the item moves to `skipped/` as `changed`, and the exit code is 1

#### Scenario: TTY item
- **WHEN** `desk run` names an item queued with `--tty`
- **THEN** nothing runs, the item stays in `pending/`, `outcome` is `not_runnable`, and the exit code is 1

### Requirement: Run by name outcomes
`desk run` SHALL report exactly one outcome: `finished`, `lost`, `skipped`, `wrong_sha`, `changed`, `not_runnable`, `not_waiting`, `not_found` or `running`. `rc` MUST be the script's exit code for `finished` and `null` for every other outcome. Every outcome but `finished` with `rc` 0 MUST exit 1, except `running`, which exits 75 with `resume` naming a `desk watch` command.

#### Scenario: Launch fails after the claim
- **WHEN** the item is claimed and its supervisor cannot start
- **THEN** `outcome` is `skipped`, `detail.item.skip_reason` is `launch-failed`, and the exit code is 1

### Requirement: Run by name exit codes and deadline
`desk run` SHALL exit 0, 1 or 75 by outcome; 2 on usage, including a missing or malformed `--sha` and a directory that is not a desk; 4 for a refused environment; 130 when interrupted and 141 when stdout closed, both after the run started. With no `--deadline` and no terminal on stdin it MUST stop following after 540 seconds. Stopping `desk run` MUST NOT stop a run it started.

#### Scenario: Deadline passes
- **WHEN** `desk run NAME --sha <hash> --deadline 1` starts a script that sleeps 3 seconds
- **THEN** it exits 75 with `outcome` `running` and a `resume` command
- **AND** the run still finishes and records its exit code

### Requirement: No run by name from an agent session
Before anything else, `desk run` MUST exit 4 when its environment holds, even with an empty value, a variable forgectl drops from every hc call as a launching session's handle, a codex or pi session marker, or `FORGECTL_DESK_ITEM`. The message MUST name every such variable, never a value, and tell the caller to report the item to the operator instead of retrying.

#### Scenario: Agent runs its own item
- **WHEN** a Claude Code session (with `CLAUDECODE=1`) runs `forgectl desk run 07-fix --sha <its own hash>`
- **THEN** it exits 4, nothing is claimed or run, and stderr names `CLAUDECODE`

#### Scenario: Malformed call from an agent
- **WHEN** an agent session runs `desk run 07-fix` with no `--sha`
- **THEN** it exits 4, not 2

### Requirement: A desk item cannot run another by name
Every item, batch step and TTY run SHALL start with `FORGECTL_DESK_ITEM` set to the item's name, so a script the desk runs cannot start another item with `desk run`.

#### Scenario: Approved item runs the next item
- **WHEN** an item started by `desk run` calls `forgectl desk run` on a second waiting item
- **THEN** the inner call exits 4 and the second item stays waiting

### Requirement: Record who started a run
A claim SHALL record `run_by` in the item's meta: `dashboard` for the dashboard's `y` and `a`, `cli` for `desk run`. `desk status NAME --json` SHALL show it as `item.run_by`, `""` for runs before the field existed.

#### Scenario: Run from the app
- **WHEN** an item was started with `desk run`
- **THEN** `desk status NAME --json` shows `item.run_by` `cli`
