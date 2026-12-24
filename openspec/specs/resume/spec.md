# resume Specification

## Purpose
`forgectl resume` finds a recent Claude Code session in any repository, moves into its working directory, restores its snapshotted tasks, and execs claude to continue or fork it.

## Requirements

### Requirement: Cross-repo session discovery
`forgectl resume [filter]` SHALL list recent sessions from Claude Code's own history and transcripts across every repository, matching the filter against repo, name, cwd, and id. A single match MUST resume directly after printing the matched row on stderr; several matches on a terminal SHALL open a picker of the newest 25.

#### Scenario: Unique filter
- **WHEN** exactly one session matches `forgectl resume forgectl`
- **THEN** stderr names the matched session and claude is exec'd in its recorded cwd

### Requirement: Headless ambiguity lists candidates with exit 1
When more than one session matches and `--dry-run` is set or stdin or stdout is not a terminal, resume MUST NOT open a picker. It SHALL print one candidate row per line on stdout and exit 1. A filter with no match MUST exit 1 with empty stdout.

#### Scenario: Ambiguous filter in a pipe
- **WHEN** a filter matches three sessions and stdout is piped
- **THEN** three candidate rows are written to stdout and the exit code is 1

#### Scenario: No match
- **WHEN** a filter matches no session
- **THEN** stdout is empty and the exit code is 1

### Requirement: Running sessions are refused unless forked
Resuming a session whose claude process is still live MUST be refused with exit 2, naming its pid, because two processes on one transcript corrupt it. `--fork` SHALL branch a new session off the transcript instead, whether or not the original is running.

#### Scenario: Live session
- **WHEN** the operator resumes a session that is running as pid 4242 without `--fork`
- **THEN** the command exits 2 and the message names pid 4242

#### Scenario: Fork a live session
- **WHEN** the operator passes `--fork` for a running session
- **THEN** claude is exec'd to fork a new session from that transcript

### Requirement: Dry run resolves without executing
`forgectl resume --dry-run` MUST print the resolved cwd and claude argv, exec nothing, never prompt, and exit with the code the real run would give, including the exit 2 refusals.

#### Scenario: Dry run of a live session
- **WHEN** `--dry-run` targets a running session
- **THEN** the argv is printed and the exit code is 2

### Requirement: Resume applies the target project's posture
The resumed session SHALL take the `[launch]` profile resolved for the session's own directory and the same injected launch environment as `forgectl launch`. With stdout not a terminal it MUST withhold `--allow-dangerously-skip-permissions`.

#### Scenario: Resume into another repo
- **WHEN** a session in a repo whose project block sets `model = "sonnet"` is resumed from elsewhere
- **THEN** the claude argv carries that repo's model

### Requirement: Bad launch proxy profile refuses with exit 2
When `[proxy] launch_profile` names an undefined or empty profile, resume MUST refuse with exit 2 before restoring any task, and this check SHALL run before `--dry-run` returns.

#### Scenario: Undefined launch profile
- **WHEN** `launch_profile = "missing"` and the operator runs `forgectl resume --dry-run x`
- **THEN** the command exits 2

### Requirement: Machine-readable listing
`forgectl resume ls --json` SHALL emit a JSON array on stdout with per-session `id`, `cwd`, `last_active`, `live`, and `tasks`, and optional `name`, `name_source`, `repo`, `branch`, `last_prompt`, `version`, and `pid`. Every subcommand MUST return rather than exec.

#### Scenario: Pre-check liveness
- **WHEN** a script runs `forgectl resume ls --json`
- **THEN** each element carries `live` and, for a live session, `pid`

### Requirement: Snapshot never fails a turn
`forgectl resume snapshot` SHALL capture each live session's `/rename` name and task bodies into a per-session JSON record in forgectl's config directory, and MUST always exit 0. Repeated snapshots MUST merge by task id and MUST keep previously captured tasks, except a task the running session deleted.

#### Scenario: Stop hook snapshot
- **WHEN** `forgectl resume snapshot --quiet` runs and a write fails
- **THEN** the command exits 0 with nothing on stdout
- **AND** the failure is reported on stderr

#### Scenario: Fewer live tasks
- **WHEN** Claude Code deletes a session's task files as it exits and a later snapshot sees fewer tasks than an earlier one
- **THEN** the earlier tasks remain in the record

### Requirement: Task restore never overwrites
On resume, restoring snapshotted tasks MUST NOT overwrite a task file that already exists for the session and MUST raise but never lower `.highwatermark`. A `--fork` SHALL report snapshotted tasks rather than restore them.

#### Scenario: Restore twice
- **WHEN** the same session is resumed twice
- **THEN** the second restore changes nothing on disk

### Requirement: Snapshot store pruning is bounded
The snapshot store SHALL self-prune at most once a day, retiring records whose Claude Code transcript is gone, and MUST refuse a pass that would retire most of the store. `FORGECTL_RESUME_NO_PRUNE` set to any non-empty value MUST disable pruning.

#### Scenario: Pruning disabled
- **WHEN** `FORGECTL_RESUME_NO_PRUNE=1` is set
- **THEN** no snapshot record is removed

### Requirement: Outdated sessions report is read-only
`forgectl resume outdated` MUST list live sessions whose recorded claude version is numerically older than the installed one, without signalling anything. It SHALL mark unparseable versions `version_unparseable`, exit 0 whether or not anything is outdated, exit non-zero only when the installed version cannot be determined, and emit `[]` under `--json` when none are outdated.

#### Scenario: Numeric comparison
- **WHEN** a session runs 2.1.99 and 2.1.100 is installed
- **THEN** the session is listed as outdated

### Requirement: Restart stops only provably safe sessions
`forgectl resume restart --outdated` MUST signal a session only after re-checking that the pid is the same claude that registered it, the status is exactly `idle`, the herdr pane's foreground is that pid, and the input line is empty. It SHALL snapshot first, then relaunch `forgectl resume --keep-permission-mode <id>` in the same pane. Exit is 0 when all sessions resumed or were skipped, 1 on failure or timeout, 2 on bad usage.

#### Scenario: Busy session waits
- **WHEN** an outdated session is busy
- **THEN** restart re-checks it until `--timeout` and does not signal it while busy

#### Scenario: Missing selector
- **WHEN** the operator runs `forgectl resume restart` without `--outdated`
- **THEN** the command exits 2

#### Scenario: Restarted session keeps its mode
- **WHEN** a session in `acceptEdits` is restarted
- **THEN** the relaunch line carries `--keep-permission-mode` and the session resumes in `acceptEdits`

### Requirement: Update hooks fire once per settled version
`forgectl resume hooks run` SHALL run `[[resume.on_update]]` entries only when the installed claude version has changed and settled; the first run records a baseline and fires nothing. Command hooks MUST run their argv with no shell and receive versions only through `FORGECTL_HARNESS`, `FORGECTL_OLD_VERSION`, `FORGECTL_NEW_VERSION`. Only `harness = "claude"` is accepted.

#### Scenario: First run
- **WHEN** `resume hooks run` runs with no recorded state
- **THEN** it records the current version and fires no hook

#### Scenario: Unsupported harness
- **WHEN** an entry sets `harness = "codex"`
- **THEN** it is refused as not supported yet

### Requirement: Hook audit trail redacts arguments
Each hook run MUST append one JSON line to `resume-hooks/runs.jsonl` recording only the command program's base name, never its arguments, and MUST keep stderr only for a failed command, truncated to 240 characters with the hook's argument values scrubbed. The files SHALL be owner-only.

#### Scenario: Webhook URL in argv
- **WHEN** a command hook's argv contains a webhook URL and it succeeds
- **THEN** the audit record names only the program base name and stores no output

### Requirement: Picker cancellation exits 130
Cancelling the interactive picker with Esc or Ctrl+C MUST print `cancelled` and exit 130.

#### Scenario: Esc in the picker
- **WHEN** the operator presses Esc in the resume picker
- **THEN** `cancelled` is printed and the exit code is 130

### Requirement: Resume can keep the session's permission mode
`forgectl resume --keep-permission-mode` SHALL start claude with the permission mode the session's transcript last recorded. When no mode is recorded, or the recorded one is refused, the posture's mode MUST apply and a note on stderr SHALL say why. Without the flag, resume MUST use the posture's mode.

#### Scenario: Mode recorded
- **WHEN** the transcript's last mode is `acceptEdits` and the flag is passed
- **THEN** resume starts claude with `--permission-mode acceptEdits`

#### Scenario: Manual resume
- **WHEN** the operator runs `forgectl resume <id>` without the flag
- **THEN** resume starts in the posture's mode

### Requirement: A kept permission mode is validated
A mode read from a transcript MUST exactly match one of Claude Code's known `--permission-mode` values before it reaches the argv. `bypassPermissions` MUST carry only when the posture could reach it: `allow_danger` on after the off-terminal clear, or the posture's own mode is `bypassPermissions`.

#### Scenario: Unknown value in the transcript
- **WHEN** the transcript's last mode is `plan --dangerously-skip-permissions`
- **THEN** resume starts in the posture's mode and its argv carries no transcript text

#### Scenario: Bypass off a terminal
- **WHEN** the transcript's last mode is `bypassPermissions` and stdout is not a terminal
- **THEN** resume starts in the posture's mode

### Requirement: Update watcher announces restarts
When the `[[resume.on_update]]` restart action restarts a session, it SHALL post a desktop notification naming the session and pane before the signal, and one summary notification counting each final state when the run ends. `resume restart` and the watcher log SHALL print a `summary` line.

#### Scenario: One session restarted
- **WHEN** the watcher restarts one idle outdated session
- **THEN** a "restarting a session" notification is posted before the stop and a summary reads `1 session(s): 1 resumed`

### Requirement: Code Mode sessions resume in Code Mode
`forgectl resume` SHALL read the last `{"type":"repl-mode"}` record for the session's own id in its transcript. When that record's `replMode` is `true`, resume MUST set `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in claude's exec environment, overriding any inherited or profile value, and `--dry-run` SHALL print it on an `env` line. When the transcript records no Code Mode, records it last as `false`, or cannot be read or is not a regular file, resume MUST NOT set the variable.

#### Scenario: Code Mode session
- **WHEN** the session's transcript records `{"type":"repl-mode","replMode":true}` for its id and the operator runs `forgectl resume <id>`
- **THEN** claude is exec'd with `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in its environment

#### Scenario: Dry run
- **WHEN** the operator runs `forgectl resume --dry-run <id>` on that session
- **THEN** stdout carries an `env` line naming `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1`

#### Scenario: Ordinary session
- **WHEN** the session's transcript has no `repl-mode` record
- **THEN** claude's environment gains no `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE` from resume

### Requirement: Code Mode on resume is transcript-driven and on only
The session's transcript selects Code Mode on resume, so anything that can write the transcript can turn Code Mode on. Resume MUST only ever set `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE` to `1`: nothing in the transcript SHALL remove or lower an inherited or profile value when the transcript does not record Code Mode on.

#### Scenario: Operator turns Code Mode on by hand
- **WHEN** detection misses and the operator runs `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1 forgectl resume <id>`
- **THEN** claude is exec'd with `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in its environment

### Requirement: A task the session deleted stays deleted
A snapshot SHALL drop a captured task when the claude process last seen with it still runs without it and either has other tasks left, or was first seen with an empty list at least a minute earlier. In every other case the snapshot MUST keep the task, including while two processes run the session.

#### Scenario: Delete one task, then exit
- **WHEN** a session with tasks 1 and 2 is snapshotted, deletes task 2, is snapshotted again and exits
- **THEN** `forgectl resume <id>` restores task 1 only

#### Scenario: Session open in two terminals
- **WHEN** two claude processes run one session and one of them exits, removing the task files
- **THEN** later snapshots keep every captured task

#### Scenario: Resumed without forgectl
- **WHEN** a session exits, is resumed with `claude --resume` and creates a new task
- **THEN** the next snapshot holds the new task and the ones captured before the exit

### Requirement: Several sessions in one resume
`forgectl resume` SHALL accept several filters and resume every session they name, each session once. When each filter matches exactly one session it MUST NOT open a picker. When any filter matches several, the matches of all filters SHALL be offered together: in the picker on a terminal, otherwise as candidate rows with exit 1. A filter that matches nothing MUST exit 1 naming it, and an empty filter among several MUST exit 2; neither resumes anything.

#### Scenario: Two ids
- **WHEN** the operator runs `forgectl resume <id-a> <id-b>`
- **THEN** both sessions open in herdr-app tabs and no picker is shown

#### Scenario: Another session's folder holds the id
- **WHEN** a filter is one session's whole id and another session's folder contains that id
- **THEN** only the session with that id matches

#### Scenario: One filter matches nothing
- **WHEN** one of three filters matches no session
- **THEN** the command exits 1 naming that filter and opens nothing

### Requirement: Picker selects one or more sessions
The interactive picker SHALL toggle the session under the cursor with Space and confirm with Enter. Enter with nothing toggled MUST choose the session under the cursor. Two sessions MUST NOT toggle together because their rows read the same.

#### Scenario: Plain Enter
- **WHEN** the operator moves to a session and presses Enter without toggling any
- **THEN** that session resumes in place

#### Scenario: Three toggled
- **WHEN** the operator toggles three sessions and presses Enter
- **THEN** each of the three opens in its own herdr-app tab

### Requirement: Batch resume opens herdr-app tabs
Two or more sessions, or any number with `--herdr`, SHALL each open through `herdr-app do tab.new` in the session's working directory, in the space that was selected when the run began. A selected space on another machine MUST be refused. Only the first tab opened SHALL take focus. One session without `--herdr` MUST replace the process as before.

#### Scenario: Focus
- **WHEN** four sessions open
- **THEN** the first `tab.new` carries `"focus":true` and the other three `"focus":false`

#### Scenario: A space on another machine
- **WHEN** the selected herdr-app space lives on another machine
- **THEN** the command refuses and opens nothing

### Requirement: A tab carries the resume flags
Each tab's argv MUST be an array running this forgectl's `resume <id>`, carrying `--keep-permission-mode`, `--fork` and `--no-danger` when the caller's run had them. It SHALL also carry the caller's `CLAUDE_CONFIG_DIR`, `XDG_CONFIG_HOME` and `FORGECTL_CLAUDE_BIN` when set. Nothing MUST be typed into an existing terminal.

#### Scenario: Permission mode
- **WHEN** a batch runs with `--keep-permission-mode`
- **THEN** every tab's argv carries `--keep-permission-mode`

### Requirement: A batch is checked before any tab opens
Every check a single resume makes SHALL run for every session before the first tab opens. If any session is refused, no tab MUST open, each refusal SHALL be printed on stderr, and the exit code SHALL be 2 when any refusal carries 2, otherwise 1. A tab that herdr-app fails to open MUST NOT stop the others; the run then exits 1 and prints the command that resumes that session by hand, shell-quoted and never cut.

#### Scenario: One session still running
- **WHEN** one of three chosen sessions is still running and `--fork` is not set
- **THEN** no tab opens and the exit code is 2

#### Scenario: One tab fails
- **WHEN** herdr-app fails to open the second of three tabs
- **THEN** the third still opens and the exit code is 1

### Requirement: Batch dry run
With `--dry-run`, a resume that would open tabs SHALL print each session's id, name, folder and tab argv, say when `allow_danger` applies in the tab, open nothing, and exit with the code the real run's checks would give.

#### Scenario: Plan two sessions
- **WHEN** the operator runs `forgectl resume --dry-run <id-a> <id-b>`
- **THEN** stdout shows both argvs and herdr-app is asked only for its command list and its layout

### Requirement: A first prompt goes to one session in place
A prompt after `--` MUST be refused with exit 2 when `--herdr` is set, when several filters are given, or when several sessions are picked.

#### Scenario: Prompt with two filters
- **WHEN** the operator runs `forgectl resume a b -- "check the drift"`
- **THEN** the command exits 2 and resumes nothing

### Requirement: Park needs a selector
`forgectl resume park` SHALL act on live sessions that match any given filter and, with `--idle`, have had no activity for that long. With neither a filter nor `--idle`, with an empty filter, or with a non-positive `--idle`, it MUST exit 2 and stop nothing. A filter that matches no live session MUST exit 1 and stop nothing.

#### Scenario: Bare park
- **WHEN** the operator runs `forgectl resume park`
- **THEN** the command exits 2 and no session is stopped

#### Scenario: Idle sessions
- **WHEN** one session was last active three hours ago and another five minutes ago, and the operator runs `forgectl resume park --idle 2h`
- **THEN** only the first is parked

### Requirement: Park stops only idle sessions
Park MUST signal a session only after checking, immediately before the signal, that the pid is the claude that registered it, its status is exactly `idle`, the terminal's foreground program is that claude, and the input line is empty. A session that fails a check, or whose terminal cannot be read, MUST be refused without waiting.

#### Scenario: Open prompt
- **WHEN** a session's status is `waiting`
- **THEN** park reports it as skipped and does not signal it

#### Scenario: Unsent draft
- **WHEN** an idle session's input line holds text
- **THEN** park reports it as skipped and does not signal it

#### Scenario: Work starts during the run
- **WHEN** a session turns busy after its first check and before the signal
- **THEN** park does not signal it

### Requirement: Park refuses sessions in use elsewhere
Park MUST refuse a session that has a subagent transcript written in the last 15 minutes, that more than one process runs, that belongs to a forgectl worker or review, that has agent terminals running under it, or that the command itself runs inside.

#### Scenario: Run from inside the session
- **WHEN** an agent runs `forgectl resume park` with a filter that matches its own session
- **THEN** that session is reported as skipped and keeps running

### Requirement: Park never stops a session it cannot bring back
Before the signal, park MUST capture the session's name and tasks, confirm that capture reached the snapshot store, make every check `forgectl resume <id>` makes, and confirm that the session's transcript holds at least one turn in the project folder for its working directory. A capture that lacks a task file present on disk is a failure. A failure MUST leave the session running.

#### Scenario: Unreadable task file
- **WHEN** one of an idle session's task files does not parse
- **THEN** park reports it as skipped, naming the task, and does not signal it

#### Scenario: No transcript
- **WHEN** an idle session has no transcript
- **THEN** park reports it as skipped and does not signal it

#### Scenario: Working directory gone
- **WHEN** an idle session's working directory was deleted
- **THEN** park reports it as skipped and does not signal it

### Requirement: Parked sessions are recorded
After the process has exited, park SHALL record the session, its working directory and the time in a parked list. A session whose process does not exit MUST be reported as failed and MUST NOT be recorded. When the record cannot be written, park MUST print the command that resumes the session by hand and exit 1. A mark SHALL end when the session runs again.

#### Scenario: Resumed by hand
- **WHEN** a parked session is resumed with `forgectl resume <id>` and a snapshot runs
- **THEN** the session is no longer parked, also after it exits again

### Requirement: Park closes only an unused pane
After a session is recorded, park SHALL close its pane when the pane's own shell holds the foreground and has no child process, or when the pane's program was claude itself. Otherwise it MUST leave the pane open and say why; that session still counts as parked.

#### Scenario: Background job in the shell
- **WHEN** the pane's shell still runs a dev server in the background
- **THEN** the session is parked and the pane stays open

### Requirement: Park exit codes and dry run
Park SHALL exit 1 when a stop or a record failed, when a signal ended the run early, or when a session was skipped and `--idle` was not given. Otherwise it SHALL exit 0. `--dry-run` MUST print what each selected session's checks say now and change nothing.

#### Scenario: A named session is busy
- **WHEN** the operator runs `forgectl resume park <id>` on a busy session
- **THEN** the command exits 1

#### Scenario: Dry run
- **WHEN** the operator runs `forgectl resume park --idle 2h --dry-run`
- **THEN** no process is signalled, no pane is closed and nothing is recorded

### Requirement: Unpark reopens parked sessions
`forgectl resume unpark` SHALL open every parked session that matches any given filter, or every one with `--all`, in a herdr-app tab running `forgectl resume --keep-permission-mode <id>` in its recorded working directory. It MUST exit 2 with neither or both, and exit 1 when a filter matches no parked session. A session that cannot be resumed MUST be reported and stay parked while the others open, and the run then exits 1.

#### Scenario: Unpark one
- **WHEN** the operator runs `forgectl resume unpark <id>`
- **THEN** a tab opens in that session's working directory and its snapshotted tasks are restored

#### Scenario: One folder is gone
- **WHEN** the operator runs `forgectl resume unpark --all` and one parked session's folder was deleted
- **THEN** the other sessions open, that one stays parked, and the exit code is 1

### Requirement: Unpark names tabs that allow danger
The parked list does not record `--no-danger`. When `allow_danger` applies in a session's tab, unpark MUST print a note that names the session.

#### Scenario: Unpark under allow_danger
- **WHEN** `allow_danger = true` and the operator runs `forgectl resume unpark <id>` without `--no-danger`
- **THEN** a note on stderr names the session and `--no-danger`

### Requirement: A session stays parked until it runs
Unpark MUST take a session off the parked list only once a live process has registered it. One that does not register within the wait SHALL stay parked, and the run SHALL say so and exit 1.

#### Scenario: Tab opens but claude does not start
- **WHEN** the tab opens and no process registers the session
- **THEN** the session is still listed as parked and the exit code is 1

### Requirement: Listings mark parked sessions
`forgectl resume ls` SHALL mark a parked session that is not running, and `--json` SHALL carry its `parked_at` time, absent otherwise. `resume ls --parked` SHALL list every parked session regardless of `--limit`.

#### Scenario: Old parked session
- **WHEN** a session parked last week is older than the newest 25
- **THEN** `forgectl resume ls --parked` lists it
