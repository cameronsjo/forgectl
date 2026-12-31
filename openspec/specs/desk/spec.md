# desk Specification

## Purpose
The desk is an operator queue for scripts and batch manifests an agent stages but will not run itself: the agent queues an item with a fixed sha256, and a person approves exactly those bytes to run once.

## Requirements

### Requirement: Unix only
Every `forgectl desk` verb SHALL run only on a Unix system. On any other system each verb MUST exit 2 with a message saying the desk is not supported on this OS.

#### Scenario: Non-Unix host
- **WHEN** any `forgectl desk` verb runs on a non-Unix system
- **THEN** it exits 2
- **AND** stderr says `forgectl desk is not supported on this OS`

### Requirement: Queue an item with a fixed hash
`forgectl desk add <file|->` SHALL require non-empty one-line `--what` and `--why`, insert `# WHAT:` and `# WHY:` (and `# TTY: yes` with `--tty`) header lines, then fix the item's sha256 and print `name=`, `kind=` and `sha256=` lines (or `{name, kind, sha256, path, warnings, duplicate, signal}` with `--json`). The kind MUST come from the extension: `.sh` is a script, `.manifest` is a batch.

#### Scenario: Queue a script
- **WHEN** an agent runs `forgectl desk add ./fix.sh --what "Merge PR 1201" --why "You own merges"`
- **THEN** the item is written to `pending/` under the next free `NN-` number
- **AND** stdout carries its `name=`, `kind=script` and the full `sha256=`
- **AND** the exit code is 0

#### Scenario: Unsafe WHAT text
- **WHEN** `--what` or `--why` is missing, empty, or holds a control or bidi character
- **THEN** `add` exits 2 and queues nothing

#### Scenario: Unusable input file
- **WHEN** `<file>` is a FIFO or device, a manifest that cannot run, or no item number is free
- **THEN** `add` exits 1 without reading a FIFO or device and queues nothing

### Requirement: Retry-safe add
`desk add` SHALL be safe to retry: when an item of the same kind with the same sha256 is already waiting in `pending/`, it MUST queue nothing, print that item with `duplicate=true` (`"duplicate": true` in JSON) and exit 0, unless `--allow-duplicate` is given. Only a waiting item counts as a duplicate.

#### Scenario: Same file added twice
- **WHEN** the same file is added twice with the same `--what` and `--why` while the first is still waiting
- **THEN** the second call queues nothing, reports the first item with `duplicate=true`, and exits 0

### Requirement: Only unchanged bytes run
An item's sha256 SHALL be fixed once, at `add` or the first time a desk sees a hand-dropped item. On approval the desk MUST read the bytes once, check the full hash (never a prefix), and run exactly those verified bytes. A pending item whose bytes changed MUST be moved to `skipped/` with `skip_reason: changed` and never run or re-armed.

#### Scenario: Script edited after queueing
- **WHEN** a pending item's file is modified after it was queued
- **THEN** the desk does not run it and moves it to `skipped/` as `changed`
- **AND** the record keeps the queued hash and the hash it found

### Requirement: Approval acts only on what is on screen
The dashboard SHALL show the selected item's first 12 sha256 hex characters with its WHAT and WHY, and `y` MUST run nothing while the window is too small to show them. The dashboard MUST NOT offer a key that runs several items at once.

#### Scenario: Rescan changes the selection
- **WHEN** a rescan, not a keypress, puts a different waiting item under the cursor
- **THEN** the next `y` refuses once instead of running the new item

#### Scenario: No run-all key
- **WHEN** the operator presses `a` on the dashboard with several waiting items
- **THEN** nothing runs and the footer does not offer `a`

### Requirement: Run at most once
A run SHALL start by renaming the item from `pending/` into `running/`, so two desks on one directory cannot both run it. An item whose number already has files in `done/` MUST be moved to `skipped/` as `name-reused` without writing over the earlier run's record.

#### Scenario: Two desks claim one item
- **WHEN** two dashboards on the same desk directory approve the same item at once
- **THEN** exactly one runs it and the other does nothing

### Requirement: Safe file handling
Pending items SHALL be opened without following symlinks, and anything other than a regular file with one link MUST be refused. Desk readers MUST refuse non-regular files without blocking on a FIFO. The desk directory and its `pending/`, `running/`, `done/`, `skipped/` subdirectories MUST be created `0700` with files `0600`.

#### Scenario: Symlink planted in pending
- **WHEN** a symlink or a hard-linked file appears in `pending/`
- **THEN** the desk refuses it and does not run it

### Requirement: Terminal-safe rendering
All item names, WHAT and WHY lines, script lines, log tails, event lines and notification text SHALL pass through the terminal-safe filter before display, so an item cannot move the cursor, set the window title or hide text. A meta `sha256` that is not 64 lowercase hex characters MUST make the item `refused` and MUST never be printed.

#### Scenario: Malformed meta hash
- **WHEN** an item's meta file holds a `sha256` that is not 64 lowercase hex characters
- **THEN** `desk status` shows the item as `refused` and does not print that value

### Requirement: Run environment
Every item, including TTY items and batch steps, SHALL start in the user's home directory, and its environment MUST omit bash startup hooks (`BASH_ENV`, `SHELLOPTS`, `BASHOPTS`, `CDPATH`, `GLOBIGNORE`, `PS4`, `POSIXLY_CORRECT`, `BASH_COMPAT`, `EXECIGNORE`, `TMOUT`, `BASH_XTRACEFD`, `FUNCNEST`, `GLOBSORT`, and every `BASH_FUNC_*`). Detached items run with stdin from `/dev/null` and survive the dashboard quitting.

#### Scenario: Desk started from a project directory
- **WHEN** an item runs from a dashboard started in `/some/project` with `BASH_ENV` set
- **THEN** the item's working directory is the home directory
- **AND** `BASH_ENV` is not in its environment

### Requirement: Read-only inspection verbs
`status`, `runs`, `show`, `watch`, `plan` and `--frame` SHALL open the desk read-only: nothing is created, moved, chmodded or written. A directory holding none of the four protocol subdirectories MUST NOT be turned into a desk; `status` prints `note: desk not found at <path>` on stderr and the empty queue (`found: false` in JSON) with exit 0.

#### Scenario: Typo in DESK_DIR
- **WHEN** `forgectl desk status` runs with `DESK_DIR` naming an empty directory
- **THEN** it prints the not-found note and an empty queue and exits 0
- **AND** no subdirectory is created

### Requirement: Item states
`desk status` SHALL report each item as one of `waiting`, `held`, `refused`, `running`, `lost`, `done` or `skipped`. A waiting item older than 24 hours MUST be flagged `stale`. A running item whose owner is gone with no `RUN-END`, or a claim with no recorded owner within 60 seconds, MUST show as `lost`. An item whose `# AFTER:` dependencies have not all finished with exit 0 MUST be `held` and cannot be claimed.

#### Scenario: Dependency not yet finished
- **WHEN** an item was added with `--after 03-enable` and `03-enable` has not finished with exit 0
- **THEN** status shows it `held` with the reason
- **AND** approving it is refused

### Requirement: Item detail names the outcome
`desk status NAME` SHALL print the item's shared status as `work_status`, with `work_on` and `work_reason` when set, matching `--json`'s `work`. When it prints an `events` path whose file does not exist, it MUST print `events_exists=false` after it.

#### Scenario: Failed run
- **WHEN** `desk status NAME` runs on a `done` item that exited 1
- **THEN** it prints `state=done`, `work_status=blocked` and `work_reason=failed: exit 1`

#### Scenario: Waiting item
- **WHEN** `desk status NAME` runs on an item that has not started
- **THEN** the `events=` line is followed by `events_exists=false`

### Requirement: Watch a run for agents
`forgectl desk watch <name>` SHALL print the item's event lines as they arrive and exit 0 on `RUN-END rc=0`; 1 on another rc, `RUN-LOST`, a skipped item or no such item; 2 on usage; 75 when `--deadline` passes first; 130 on SIGINT or SIGTERM; and 141 when stdout closes. On 75 and 130 the last line MUST be `resume=forgectl desk watch NAME --skip N ...`. With no `--deadline` and no terminal on stdin it MUST stop after 540 seconds.

#### Scenario: Deadline reached while pending
- **WHEN** an agent runs `forgectl desk watch 17-fix --deadline 60` and nobody approves the item within 60 seconds
- **THEN** it exits 75
- **AND** the last line is a `resume=` command with `--skip N` naming the lines already printed

### Requirement: Watch with no deadline
`forgectl desk watch <name> --deadline 0` and `forgectl desk watch --responses <id> --deadline 0` MUST wait with no deadline, with or without a terminal on stdin. A run watch SHALL end only with the run, a skip, a lost run or a signal; a responses watch only when the ask is answered, is withdrawn, or on a signal. A `resume=` line such a watch prints MUST carry `--deadline 0`.

#### Scenario: No deadline
- **WHEN** an agent with no terminal on stdin runs `forgectl desk watch 17-fix --deadline 0` and the operator approves the item after more than 540 seconds
- **THEN** the watch is still running when the item starts
- **AND** it exits 0 when the run ends with rc 0, or 1 when it ends with another rc or the item is skipped

### Requirement: Skip and clear lost runs
`forgectl desk skip <name> --reason TEXT` SHALL move a waiting item to `skipped/` (`reason=operator`) or a lost run out of `running/` (`reason=lost`), recording the text as `skip_note` with `skipped_by: cli`. A live run MUST be refused with exit 1. Skipping an already skipped item MUST change nothing, report `already=true`, and exit 0. A reason that is empty, over 200 characters, or holds control or bidi characters MUST exit 2.

#### Scenario: Retry a skip
- **WHEN** `desk skip 17-fix --reason "superseded"` runs on an item already in `skipped/`
- **THEN** it prints the originally recorded reason and note with `already=true`
- **AND** exits 0 without changing the item

### Requirement: Nothing is deleted on its own
`forgectl desk prune` SHALL be the only command that deletes an item's files, and only protocol files of `done/` and `skipped/` items older than `--days` (default 30). It MUST never touch `pending/`, `running/`, unknown files, symlinks or the desk root, and `--dry-run` MUST delete nothing. `--days` below 1 MUST exit 2; a desk that is a symlink or another user's MUST be refused with exit 1.

#### Scenario: Dry-run prune
- **WHEN** `forgectl desk prune --days 30 --dry-run` runs
- **THEN** it prints `would_prune=<n>` and one line per item a real prune would remove
- **AND** deletes nothing

### Requirement: Batch manifests
A `.manifest` item SHALL hold one step per line as `<step> [after=a,b] [timeout=S] [private] -- <command>`, run in dependency waves at most 4 at a time. A timed-out step MUST receive SIGTERM to its process group, SIGKILL 5 seconds later, and rc 124. A failed step MUST skip its dependents. A `private` step's output MUST be kept out of the combined log, and its `STEP_OUT` values of 6 or more characters replaced in later output with `<redacted:OUT_<step>_<key>>`.

#### Scenario: Step fails
- **WHEN** step `build` exits non-zero in a batch where `stage` has `after=build`
- **THEN** `stage` is skipped
- **AND** the batch ends with rc 1

### Requirement: Repeated manifest options
Repeated `after=` options on one manifest step SHALL add up, and `timeout=` MUST appear at most once per step.

#### Scenario: Repeated after= options
- **WHEN** a manifest step reads `c after=a after=b -- <command>`
- **THEN** `c` waits on both `a` and `b`
- **AND** a failure of either one skips `c`

#### Scenario: Repeated timeout
- **WHEN** a manifest step gives `timeout=` twice
- **THEN** the manifest is refused with an error naming the line and the step

### Requirement: Operator signal on add
When an item is queued, `add` SHALL notify the operator inside a herdr pane (a notification plus the pane's blocked state) and on macOS (a desktop notification), each switchable off under `[desk]` `notify_herdr` and `notify_macos`. A signal that fails MUST be reported as a `warning: operator signal failed:` line and MUST NOT fail the add.

#### Scenario: herdr notification fails
- **WHEN** `desk add` queues an item and the herdr notification call fails
- **THEN** the item is still queued and the exit code is 0
- **AND** stderr carries a `warning: operator signal failed:` line naming the setting that turns it off

### Requirement: Manifest timeout bound
A manifest step's `timeout=` MUST be at most 9223372036 seconds, the largest whose deadline fits a duration. A larger value SHALL be refused as a manifest error, never run with a deadline that has already passed.

#### Scenario: Timeout too large
- **WHEN** a manifest step reads `a timeout=9223372037 -- sleep 1`
- **THEN** the manifest is refused with a bad timeout error naming the line and the step

### Requirement: Asks on a remote host
When `FORGECTL_DESK_ASKS_HOST` is set and none of `--dir`, `DESK_DIR` and `CLAUDE_DESK_DIR` is given, `desk ask`, `desk asks`, `desk respond` and `desk watch --responses` SHALL run on that host over ssh. Every other desk verb SHALL stay local. `desk ask --notify` MUST be refused while asks are remote.

#### Scenario: Notify while remote
- **WHEN** `desk ask --notify self` runs with a remote host set
- **THEN** nothing is sent and the exit code is 2

#### Scenario: A local desk named
- **WHEN** `DESK_DIR` is set as well as the host
- **THEN** `desk ask` records the ask in the local desk

### Requirement: Validated remote host and binary
The host MUST match `^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`. The remote binary (`FORGECTL_DESK_ASKS_REMOTE_BIN`, default `forgectl`) MUST be an absolute path or a bare name. Any other value SHALL be refused with exit 2 and an error naming the expected shape.

#### Scenario: A host that is an option
- **WHEN** `FORGECTL_DESK_ASKS_HOST` is `-oProxyCommand=sh`
- **THEN** ssh is not run and the exit code is 2

### Requirement: Quoted remote command
ssh SHALL be run without a local shell, and every word of the remote command MUST be single-quoted for a POSIX shell.

#### Scenario: A hostile reply
- **WHEN** `desk respond ASK-ID reply -- '$(touch x); y'` runs with a remote host set
- **THEN** the host records the reply text byte for byte and the remote shell runs nothing from it

### Requirement: Remote outcome passes through
The remote output SHALL stream unchanged and its exit code SHALL pass through. An ssh failure SHALL exit 255 with an error naming the host and saying nothing was recorded unless the connection dropped after the request was sent.

#### Scenario: No connection
- **WHEN** ssh exits 255
- **THEN** `desk ask` exits 255 with an error naming the host and saying the ask was not recorded unless the connection dropped after sending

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
A claim SHALL record `run_by` in the item's meta: `dashboard` for the dashboard's `y`, `cli` for `desk run`. `desk status NAME --json` SHALL show it as `item.run_by`, `""` for runs before the field existed.

#### Scenario: Run from the app
- **WHEN** an item was started with `desk run`
- **THEN** `desk status NAME --json` shows `item.run_by` `cli`

### Requirement: Withdraw an ask
`desk withdraw ASK-ID --reason TEXT` SHALL close an open or snoozed ask in state `withdrawn`. A withdrawal MUST NOT be an answer: every later response SHALL be refused, no notify SHALL be sent, and `withdrawn` MUST NOT be a kind that `desk respond`, `--allow` or an operator front end can produce. `--reason` is required, one line of at most 500 characters.

#### Scenario: Respond after withdraw
- **WHEN** an ask has been withdrawn and `desk respond ASK-ID done` runs
- **THEN** it exits 1 and the ask stays withdrawn

#### Scenario: Withdrawn is not a response kind
- **WHEN** `desk respond ASK-ID withdrawn` runs
- **THEN** it exits 2 and nothing is recorded

### Requirement: Only the asker withdraws
`desk ask` SHALL store an asker token derived from `$CLAUDE_CODE_SESSION_ID`, never from a flag. `desk withdraw` SHALL refuse with exit 4 when the caller's token differs from the stored one, when the caller has no session id, or when the ask stored no token, unless `--from-other` is passed. A `--from-other` withdrawal SHALL be recorded as such and shown with the withdrawal.

#### Scenario: Another session
- **WHEN** a session other than the asker runs `desk withdraw ASK-ID --reason x`
- **THEN** it exits 4 and the ask stays open

#### Scenario: Through the asks host
- **WHEN** `FORGECTL_DESK_ASKS_HOST` is set and another session runs `desk withdraw`
- **THEN** the host checks the token the client sent as `FORGECTL_DESK_ASKER` and the exit code is 4

### Requirement: A watcher fails closed on withdraw
`desk watch --responses ASK-ID` SHALL print the withdrawal as a JSON line with state `withdrawn` and exit 79 when the ask is withdrawn.

#### Scenario: Watch a withdrawn ask
- **WHEN** an ask is withdrawn and its asker runs `desk watch --responses ASK-ID`
- **THEN** stdout carries a line with `"state":"withdrawn"` and the reason, and the exit code is 79

### Requirement: Withdrawals are visible
A withdrawal SHALL show with its reason in `desk asks --all`, `desk asks ASK-ID` and the `desk serve` history. Withdrawn asks MUST NOT count against the open-ask limits.

#### Scenario: Limit after withdraw
- **WHEN** an asker is at its open-ask limit and withdraws one ask
- **THEN** its next `desk ask` is recorded

### Requirement: Failed run in the focus panel
When the selected row is a failed run, the focus panel SHALL show, in place of a script preview, the last non-blank lines of the run's log, sanitized as the log view sanitizes them, and MUST leave out the runner's `EXIT=` line. A batch's failed step SHALL come first. With no log line to show, the panel SHALL fall back to its `l to view the log` hint.

#### Scenario: Failed script
- **WHEN** the cursor is on a failed script whose log ends `error: no 0.69.0 section` then `EXIT=1`
- **THEN** the focus panel shows `error: no 0.69.0 section` and not `EXIT=1`

#### Scenario: Failed batch
- **WHEN** the cursor is on a failed batch whose step `test` failed
- **THEN** the focus panel names `failed step test` above the log's last lines

### Requirement: Cut failed-run log
When the log tail the focus panel reads starts mid-line, that partial line MUST NOT be shown, unless it is the only line the tail holds besides the `EXIT=` line. Then the panel SHALL show that line's end, marked with a leading `…`.

#### Scenario: One line longer than the read
- **WHEN** a failed run's log ends in a single line longer than the tail the panel reads
- **THEN** the focus panel shows that line's end after a leading `…`, not only the hint

### Requirement: Dashboard waiting row
While items wait for approval, the dashboard SHALL report `blocked` with `kind=permission` and `<N> waiting` over OSC 7501, under the record id `forgectl-desk` (a sibling of the `forgectl` id), or as the root record on a host that takes only that (herdr-core, herdr-app) outside tmux, screen and zellij. It MUST clear the row when there is nothing to report and when it exits, and SHALL re-assert the row after each TTY item ends, with `clear` when there is nothing to report.

#### Scenario: Items wait
- **WHEN** the dashboard runs outside herdr and two items wait
- **THEN** it reports `blocked` with `2 waiting` under `id=forgectl-desk`

#### Scenario: Root-record host
- **WHEN** the dashboard runs on a host that takes only the root record and two items wait
- **THEN** it reports `blocked` with `2 waiting` as the root record, with no id

#### Scenario: Root-record host under a multiplexer
- **WHEN** the dashboard runs in a tmux, screen or zellij pane on a host that takes only the root record and two items wait
- **THEN** it reports `blocked` with `2 waiting` under `id=forgectl-desk`

#### Scenario: A TTY item's own report
- **WHEN** a TTY item that ran forgectl ends while items still wait
- **THEN** the dashboard sends its waiting count again on its next scan

#### Scenario: A TTY item ends with nothing to report
- **WHEN** a TTY item exits 0 and no items wait
- **THEN** the dashboard sends `clear`, even if it had raised no row

### Requirement: Waiting row in herdr
The dashboard MUST NOT report its waiting row when the herdr signal goes out (a herdr session with the herdr CLI found and `notify_herdr` on). In a herdr session where that signal is off, it SHALL report the row.

#### Scenario: herdr signal on
- **WHEN** the dashboard runs in a herdr session with the herdr CLI found and `notify_herdr` on
- **THEN** it reports no OSC 7501 waiting row

#### Scenario: herdr signal off
- **WHEN** the dashboard runs in a herdr session with `notify_herdr = false` and items wait
- **THEN** it reports the OSC 7501 waiting row

### Requirement: Warn on a TTY item's stdin redirect
When a script queued as a TTY item redirects a command's stdin from `/dev/tty`, `desk add` SHALL print a `warning:` line on stderr (an entry in `warnings` with `--json`). It MUST name the line in the caller's file, say the item already has a terminal, and say to drop the redirect unless the script replaced stdin there. The warning MUST NOT refuse the item or change its bytes, sha256 or exit code.

#### Scenario: Redirect on a command
- **WHEN** an agent runs `desk add ./login.sh --tty` and line 2 of the file is `bun login < /dev/tty`
- **THEN** stderr carries a `warning:` line that names line 2 and says to drop the redirect
- **AND** the item is queued and the exit code is 0

#### Scenario: Prompt inside a read loop
- **WHEN** a TTY item's script runs `read -r ok < /dev/tty` inside `while read -r f; do …; done < list.txt`
- **THEN** the warning says to keep the redirect where a pipe, a loop's input or `exec` replaced stdin

### Requirement: No warning without a redirected command
`desk add` MUST NOT print the stdin redirect warning for a presence check that runs no command (`: < /dev/tty`), a comment, quoted text, or a script that is not a TTY item.

#### Scenario: Presence check
- **WHEN** the only redirect in a TTY item's script is `: < /dev/tty`
- **THEN** `add` queues the item and prints no such warning

#### Scenario: Not a TTY item
- **WHEN** a script with `bun login < /dev/tty` is queued without `--tty` and carries no `# TTY: yes` line
- **THEN** `add` prints no such warning

### Requirement: Dashboard reports a TTY item's outcome
While a TTY item has the terminal, the dashboard SHALL report `working`, `<item> running`. A TTY item that exits non-zero SHALL be reported as `blocked` with no kind, `<item>: exit <rc> · log <path>`, until the next TTY item starts or the dashboard exits, after the waiting count while items wait. An item's failure MUST NOT be reported as `state=error`.

#### Scenario: A TTY item fails
- **WHEN** TTY item `232-eval` exits 1 and no items wait
- **THEN** the dashboard reports `blocked`, `232-eval: exit 1 · log ~/<desk>/done/232-eval.log`, and no `state=error`

#### Scenario: Items wait after a failure
- **WHEN** two items wait after TTY item `232-eval` failed
- **THEN** the dashboard reports `blocked` with `kind=permission`, `2 waiting · 232-eval: exit 1 · log <path>`

#### Scenario: The next item starts
- **WHEN** another TTY item starts after a failure
- **THEN** the dashboard reports `working` with that item's name and drops the failure

### Requirement: Dashboard reports its own crash
When the dashboard crashes (a panic, whether the TUI recovered it or it is still unwinding), it SHALL report `error` with `desk stopped unexpectedly`, whatever it reported before. Every other return MUST clear the row.

#### Scenario: Dashboard panics
- **WHEN** the dashboard panics after a TTY item failed
- **THEN** it reports `error`, `desk stopped unexpectedly`

#### Scenario: Operator quits
- **WHEN** the operator quits the dashboard after a TTY item failed
- **THEN** it sends `clear`

### Requirement: No program status from inside a desk item on a root-record host
A forgectl process with `FORGECTL_DESK_ITEM` set MUST NOT write OSC 7501 on a host that takes only the terminal's root record, since that record is the dashboard's. Under tmux, screen or zellij, where reports carry an id even on such a host, it SHALL report as any other forgectl process does. On a host that takes id'd records it SHALL report as any other forgectl process does.

#### Scenario: A failing forgectl inside a TTY item on herdr-app
- **WHEN** a TTY item runs a forgectl command that fails, in a herdr-app terminal
- **THEN** that command writes no OSC 7501 report

#### Scenario: The same on an id'd host
- **WHEN** the same item runs in a cmux terminal
- **THEN** the command reports under `id=forgectl` as usual

### Requirement: Add prints the watch command
`forgectl desk add --watch` SHALL print, as its last line, `watch=forgectl desk watch <name> --deadline 0`, followed by `--dir <dir>` when `--dir` was given, and under `--json` a `watch` field with the same command. A `--dir` that cannot be written as one shell word MUST be refused with exit 2 before anything is queued. Without `--watch` the output MUST NOT change.

#### Scenario: Add with --watch
- **WHEN** an agent runs `forgectl desk add ./merge.sh --what W --why Y --watch` and the item is queued as `17-merge`
- **THEN** the output ends with `watch=forgectl desk watch 17-merge --deadline 0`

### Requirement: Ask prints a no-deadline watch command
`forgectl desk ask --watch` SHALL print its `watch=` line as `forgectl desk watch --responses <id> --deadline 0` instead of the default `--deadline 540`, and under `--json` a `watch` field. The `watch=` line MUST name `--dir` when one was given.

#### Scenario: Ask with --watch
- **WHEN** an agent runs `forgectl desk ask --title T --watch` and the ask is recorded as `ask-1a2b3c4d`
- **THEN** the `watch=` line is `forgectl desk watch --responses ask-1a2b3c4d --deadline 0`
- **AND** that watch, with no terminal on stdin, exits 0 once the ask is answered, however long that takes, or 79 when it is withdrawn

### Requirement: One waiting count on the dashboard
The dashboard SHALL count waiting items once, in its header, with the mark the queue rows give a waiting item, and the open asks beside them. The header MUST NOT show the forgectl version or the host name; it SHALL show the desk directory.

#### Scenario: Items wait while others run
- **WHEN** three items wait and two run
- **THEN** the header reads `desk ◌ 3 waiting`, the queue panel's tab reads `● 2 running`, and `3 waiting` appears nowhere else

#### Scenario: Items and asks
- **WHEN** one item waits and two asks are open
- **THEN** the header reads `desk ◌ 1 waiting · ◇ 2 asks`

### Requirement: Hash row in the focus panel
The focus panel SHALL draw the selected item's short sha256 and state on their own row under its name. When the window has no row to spare for it, the hash SHALL share the name's row, and the hash MUST NOT be the part that is cut.

#### Scenario: Default pane width
- **WHEN** a waiting item is selected in a window 66 columns wide with rows to spare
- **THEN** one row reads `sha256 <12 hex> · unchanged since queued 12m ago`, uncut

#### Scenario: Shortest window
- **WHEN** the window is 10 rows tall and the item's WHAT and WHY take one row each
- **THEN** the hash is on the name's row and `y` runs the item

### Requirement: Queue row shows the WHAT
A queue row for an item that has not run SHALL end in the item's WHAT, led by `stale` when it is stale. A running or finished row SHALL end in its bar and its length or exit code.

#### Scenario: Waiting item
- **WHEN** `01-merge` waits with WHAT `Merge the release branch`
- **THEN** its row reads `◌ waiting  01 merge` followed by `Merge the release branch`

### Requirement: Timeline panel only when it adds something
The dashboard SHALL draw its timeline panel as one line, `timeline · N items · t to open`, until an item has finished or been skipped.

#### Scenario: Only waiting items
- **WHEN** twelve items wait and none has finished or been skipped
- **THEN** the timeline is one line and the queue panel may take the rows it leaves

### Requirement: Run view events in plain words
The run view SHALL show a desk run's events in plain words, and `o` SHALL switch them to the lines as written and back. An event it has no words for MUST be shown as written.

#### Scenario: Failed batch
- **WHEN** step `test` exits 1 after 0.4 seconds and `publish` depends on it
- **THEN** the events read `test failed · exit 1 after 0.4s` and `publish skipped · test failed`

### Requirement: Changed item line counts
The desk SHALL record how many lines an item has when its hash is fixed, and how many it has when it is skipped as `changed`. The focus panel SHALL show each count beside its hash when both are recorded.

#### Scenario: One line appended
- **WHEN** a four-line script gains a line after it was queued
- **THEN** the panel reads `queued <12 hex> (4 lines), now <12 hex> (5 lines)`

#### Scenario: Queued before the counts existed
- **WHEN** the item's meta holds no line count
- **THEN** the panel shows both hashes and no count

### Requirement: Runs name an item as status does
`desk runs --json` and `desk show --json` SHALL give each desk item's `state` and `item_kind` with the values `desk status --json` gives as `state` and `kind`. For a log, `state` MUST be `running`, `done` or `unknown` and `item_kind` MUST be `""`. `live` and `kind` SHALL keep their values.

#### Scenario: Finished script
- **WHEN** a script item has finished and `desk runs --json` and `desk status --json` both list it
- **THEN** its `state` is `done` in both and `item_kind` equals status's `kind`, `script`, while `live` is still `ended` and `kind` still `desk`

#### Scenario: Replay
- **WHEN** `desk show NAME --json --at 1` replays a finished run
- **THEN** `state` is the state after that event, as `live` is, not `done`

#### Scenario: Replay of an item that never ran
- **WHEN** `desk show NAME --json --at 0` names a waiting, held or skipped item with no events
- **THEN** `state` is still the item's own, not `running`

### Requirement: Watch verdict as JSON
`forgectl desk watch <name> --json` SHALL print no event lines and, when the watch stops, one object `{"outcome","rc","resume","detail"}` on stdout in the shape of `desk run --json`, with `outcome` one of `finished`, `lost`, `skipped`, `not_found` or `running`. Exit codes MUST be the same as without `--json`. `resume` MUST be empty unless `outcome` is `running`. On 130 and 141 it SHALL write one failure object carrying `resume` to stderr. `--json` with `--responses` MUST exit 2.

#### Scenario: Watched run fails
- **WHEN** an agent runs `forgectl desk watch 17-fix --json` and the run ends with rc 3
- **THEN** stdout is one object with `outcome` `finished` and `rc` 3, stderr is empty, and the exit code is 1

#### Scenario: Deadline passes with --json
- **WHEN** `forgectl desk watch 17-fix --json --deadline 60` runs and nobody approves the item within 60 seconds
- **THEN** it exits 75 with `outcome` `running` and a `resume` command that keeps `--json`

### Requirement: Import asks from a checklist issue
`desk import-linear ISSUE-URL` SHALL read a Linear issue's description as markdown, from stdin or `--file`, and record one ask for each unchecked checklist item. The item's line SHALL become the title and the lines nested under it the steps. A ticked item MUST NOT become an ask. It MUST NOT contact Linear, and MUST NOT read or store a Linear credential.

#### Scenario: Unchecked and ticked items
- **WHEN** the text holds `- [ ] Approve the key` and `- [x] Done already` under `## Now`
- **THEN** one ask titled `Approve the key` is recorded in the `now` bucket

#### Scenario: No checklist
- **WHEN** the text holds no checklist item
- **THEN** nothing is recorded and the exit code is 1

#### Scenario: Commented-out item
- **WHEN** an unchecked item sits inside a multi-line HTML comment
- **THEN** no ask is recorded for it

### Requirement: Import buckets come from headings
The nearest heading above an item that names a bucket, by its label or its name, SHALL pick the ask's bucket. An item under no such heading SHALL be left out and listed, unless `--bucket` names a bucket for it.

#### Scenario: Another heading
- **WHEN** an unchecked item sits under `## Acceptance criteria` and `--bucket` is not given
- **THEN** no ask is recorded for it, and the output lists it with its heading

### Requirement: Import does not repeat an ask
Each imported ask SHALL carry a link to the issue whose fragment is the item's key. The key SHALL be made only from the text of the item's own line, link targets included, and MUST NOT depend on its bucket, order, nesting or any ticked box. An item whose key is already on an ask in the log MUST NOT be recorded again, whatever that ask's state. The output SHALL say it was already asked and that rewording asks again.

#### Scenario: Import twice
- **WHEN** the same text is imported again after one of its asks was answered
- **THEN** no ask is recorded

#### Scenario: Reworded item
- **WHEN** an item's own line changes and the text is imported again
- **THEN** the item is recorded as a new ask

#### Scenario: Moved item
- **WHEN** an imported item moves under another bucket's heading and the text is imported again
- **THEN** no ask is recorded, and the output lists the item as already asked

### Requirement: Import asks a repeated text once
When several items that have a bucket share a text, `desk import-linear` SHALL import the first and list the others as skipped, saying to word them differently.

#### Scenario: Repeated text
- **WHEN** `- [ ] Review PR` sits under both `## Now` and `## Coming`
- **THEN** one ask is recorded, in the `now` bucket, and the output lists the other item as skipped

### Requirement: Import keeps the open-ask limits
An import SHALL stop adding asks at the limits `desk ask` has, report the items left and exit 1. A later import SHALL add them.

#### Scenario: More items than the limit
- **WHEN** one asker with no open asks imports 22 items
- **THEN** 20 are recorded, 2 are reported as left, and the exit code is 1

### Requirement: Flowchart draws a retry check
A lens's `[[step]]` MAY set `retry` (1 to 99), a question in `check`, and a `label`. The flowchart SHALL name the step by its label, and SHALL draw a decision after a step with `retry` whose "no" branch loops back to it and says how many retries were used. A step that starts again in the same run counts as a retry. The view MUST NOT stop or change the run. `check` without `retry` MUST be refused.

#### Scenario: One retry used
- **WHEN** a step with `check = "tests pass?"` and `retry = 2` started, failed and started again
- **THEN** the chart draws `tests pass?` after it with `retry 1 of 2`

#### Scenario: App restarted into the same log
- **WHEN** the run ended and the step starts again
- **THEN** the start is not counted as a retry

### Requirement: Flowchart shows a lens's counters
A lens MAY list up to 8 `[[counter]]` fields. The flowchart SHALL show the sum of each field's whole numbers of zero or more over the run's events shown, and with `rate = true` the sum per minute. A start after the run's end begins a new sum. A window too short for the timeline MAY leave the counters out. A counter whose field no event carries SHALL be left out.

#### Scenario: Totals
- **WHEN** two events carry `requests` 10 and 20 in a finished run that lasted two minutes, and the counter has `rate = true`
- **THEN** the chart shows `requests 30 (15/min)`

### Requirement: A lens can set the layout
A lens's top-level `layout`, `list` or `flow`, SHALL set how `desk show --live` draws its runs when `--layout` is not given. `--layout` SHALL override it.

#### Scenario: Lens asks for the flowchart
- **WHEN** the lens has `layout = "flow"` and `desk show --live` runs with no `--layout`
- **THEN** the flowchart is drawn

### Requirement: Desk web page sign-out
The `desk serve` page SHALL offer to sign out. Signing out MUST make the server refuse that session's cookie from then on, for reads and writes, after a restart too, and MUST leave other browsers' sessions alone. The record of it MUST NOT hold the cookie. When the record cannot be read, the server SHALL refuse every session. When it cannot be written, the sign-out SHALL fail with an error.

#### Scenario: Copied cookie
- **WHEN** a browser signs out and its old cookie is sent again
- **THEN** the server answers 401

#### Scenario: Forged sign-out
- **WHEN** a POST to `/sign-out` carries a wrong CSRF token
- **THEN** it is refused with 403 and the session stays valid

### Requirement: Desk web page shows a look-alike host
A link that shows its own URL, in an ask's links or its steps, SHALL show the host's ASCII (punycode) form beside it when the two differ. A host with no safe ASCII form SHALL be marked as unsafe.

#### Scenario: Unlabelled Unicode host
- **WHEN** an ask links `https://іthub.com/x`, spelled with a Cyrillic letter, with no label
- **THEN** the page shows the host's `xn--` name beside the link

### Requirement: Dashboard lists open asks
The dashboard and `desk --frame` SHALL list every open ask on the local desk in the queue panel, after the pending items and before the running ones, by bucket with the most urgent first. A row SHALL show the ask's bucket and title. Snoozed, answered and withdrawn asks MUST NOT be listed. The focus panel SHALL show a selected ask's title, bucket, asker and age, and the first of its steps and links, and `v` SHALL show the whole ask. Every agent string MUST pass through the terminal-safe renderer.

#### Scenario: One ask and one script
- **WHEN** one script waits and one ask is open
- **THEN** the queue lists the script and then the ask, with the script selected when the dashboard opens

#### Scenario: Asks and no queue
- **WHEN** `desk --frame` runs on a directory that holds an open ask and none of the four protocol subdirectories
- **THEN** the frame lists the ask and no subdirectory is created

#### Scenario: Unreadable asks log
- **WHEN** the asks log cannot be read
- **THEN** a line under the header says so when the window has room for it, and a waiting script can still be run

### Requirement: Dashboard answers an ask
With an ask selected, `d` (done), `r` (reply), `l` (link) and `s` (snooze) SHALL each open a prompt that names the ask, and record its answer in the asks log with origin `operator`. Only the kinds the ask allows SHALL be offered or accepted. Done MUST be confirmed with `enter`; a further `d` MUST NOT confirm it. The answer MUST go to the ask the prompt opened on, also after a rescan has moved the cursor.

#### Scenario: Held d
- **WHEN** the operator holds `d` on the first of several asks
- **THEN** the prompt for that ask stays open and no ask is answered

#### Scenario: Another ask takes the row
- **WHEN** a rescan, not a key, puts a different ask under the cursor and the operator presses `d`
- **THEN** that key is refused once, and a second `d` opens the prompt

#### Scenario: Ask withdrawn under the prompt
- **WHEN** the ask a prompt opened on is withdrawn and the operator then confirms
- **THEN** nothing is recorded, for that ask or the one now under the cursor

### Requirement: Approval key never acts on an ask
With an ask selected, `y` MUST do nothing: it runs no item, answers no ask, and neither confirms nor cancels an open done or snooze prompt. In a reply or link being typed it is a letter. When the cursor lands on a waiting item because the operator answered an ask, a `y` within one second SHALL be refused as after a skip. When an ask leaves the queue by itself and a waiting item takes its place under the cursor, the next `y` SHALL be refused once.

#### Scenario: y on an ask
- **WHEN** an ask is selected, a script waits, and the operator presses `y`
- **THEN** no item runs and the frame does not change

#### Scenario: Answer, then a quick y
- **WHEN** the operator answers an ask, the cursor lands on a waiting script, and `y` follows within a second
- **THEN** nothing runs and the footer says the cursor just moved

#### Scenario: Ask withdrawn under the cursor
- **WHEN** the selected ask is withdrawn and a waiting script takes its place
- **THEN** the next `y` refuses once, however long after

### Requirement: Text meant for an ask runs no script
When `j` or `k` reaches a waiting item in a run of keys, with no one-second pause, that began on an ask, a `y` before such a pause SHALL be refused as after a skip.

#### Scenario: Text typed with no prompt open
- **WHEN** `r` on an ask is refused, or `enter` has just sent a reply, a script waits above, and the operator types "ok yes" without a pause
- **THEN** no script runs

### Requirement: Desk ui is the dashboard
`forgectl desk ui` SHALL open the dashboard, and `desk ui --frame` SHALL print what `desk --frame` prints.

#### Scenario: Same frame
- **WHEN** `desk ui --frame` and `desk --frame` run on the same desk at the same moment
- **THEN** their output is identical

### Requirement: Dashboard follows a replaced asks log
When the asks log is gone, another file, or shorter than what the dashboard has read, the dashboard SHALL drop what it read and show the log that is there now.

#### Scenario: Log moved aside
- **WHEN** the operator moves `asks/log.jsonl` aside while the dashboard is open, and a new ask is recorded
- **THEN** the dashboard lists only the new ask
