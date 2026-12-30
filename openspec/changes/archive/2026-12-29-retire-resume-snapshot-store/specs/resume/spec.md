## ADDED Requirements

### Requirement: Legacy snapshot stub never fails a turn
`forgectl resume snapshot` SHALL remain registered as a hidden no-op command accepting `--quiet` and MUST always exit 0 without reading or writing session or task files, so already-running Claude Code sessions carrying a legacy Stop hook never fail a turn.

#### Scenario: Legacy Stop hook snapshot
- **WHEN** `forgectl resume snapshot --quiet` runs
- **THEN** the command exits 0 with nothing on stdout or stderr and writes nothing to disk

### Requirement: Park verifies transcript and resume preconditions before stopping
Before the signal, park MUST make every check `forgectl resume <id>` makes and confirm that the session's transcript holds at least one turn in the project folder for its working directory. A failure MUST leave the session running.

#### Scenario: No transcript
- **WHEN** an idle session has no transcript
- **THEN** park reports it as skipped and does not signal it

#### Scenario: Working directory gone
- **WHEN** an idle session's working directory was deleted
- **THEN** park reports it as skipped and does not signal it

## MODIFIED Requirements

### Requirement: Cross-repo session discovery
`forgectl resume [filter]` SHALL list recent sessions from Claude Code's own history, live registry, and per-project transcripts across every repository, matching the filter against repo, name, cwd, and id. A single match MUST resume directly after printing the matched row on stderr; several matches on a terminal SHALL open a picker of the newest 25.

#### Scenario: Unique filter
- **WHEN** exactly one session matches `forgectl resume forgectl`
- **THEN** stderr names the matched session and claude is exec'd in its recorded cwd

#### Scenario: Exited session created via /clear
- **WHEN** an exited session has a transcript under `~/.claude/projects/` with a recorded working directory and no entry in `history.jsonl`
- **THEN** `forgectl resume` and `forgectl resume ls` discover it from its transcript

### Requirement: Bad launch proxy profile refuses with exit 2
When `[proxy] launch_profile` names an undefined or empty profile, resume MUST refuse with exit 2 before changing anything on disk, and this check SHALL run before `--dry-run` returns.

#### Scenario: Undefined launch profile
- **WHEN** `launch_profile = "missing"` and the operator runs `forgectl resume --dry-run x`
- **THEN** the command exits 2

### Requirement: Restart stops only provably safe sessions
`forgectl resume restart --outdated` MUST signal a session only after re-checking its pid identity, `idle` status, herdr pane foreground ownership, and empty input line, and confirming its transcript or history is on disk before relaunching `forgectl resume --keep-permission-mode <id>`. If `herdr` 0.9 is absent or pane listing fails with no `HERDR_PANE_ID` sessions, it MUST return an error. Exit is 0 when all resumed or skipped, 1 on failure or timeout, 2 on bad usage.

#### Scenario: Busy session waits
- **WHEN** an outdated session is busy
- **THEN** restart re-checks it until `--timeout` and does not signal it while busy

#### Scenario: Missing selector
- **WHEN** the operator runs `forgectl resume restart` without `--outdated`
- **THEN** the command exits 2

#### Scenario: Restarted session keeps its mode
- **WHEN** a session in `acceptEdits` is restarted
- **THEN** the relaunch line carries `--keep-permission-mode` and the session resumes in `acceptEdits`

#### Scenario: Missing herdr 0.9 binary with outdated sessions
- **WHEN** `herdr` 0.9 is not installed and one or more outdated sessions exist
- **THEN** `forgectl resume restart --outdated` fails with exit 1 instead of reporting all sessions skipped

### Requirement: Parked sessions are recorded
After the process has exited, park SHALL record the session, its working directory and the time in a parked list. A session whose process does not exit MUST be reported as failed and MUST NOT be recorded. When the record cannot be written, park MUST print the command that resumes the session by hand and exit 1. A mark SHALL end when the session runs again.

#### Scenario: Resumed by hand
- **WHEN** a parked session is resumed with `forgectl resume <id>`
- **THEN** the session is no longer parked, also after it exits again

### Requirement: Unpark reopens parked sessions
`forgectl resume unpark` SHALL open every parked session that matches any given filter, or every one with `--all`, in a herdr-app tab running `forgectl resume --keep-permission-mode <id>` in its recorded working directory. It MUST exit 2 with neither or both, and exit 1 when a filter matches no parked session. A session that cannot be resumed MUST be reported and stay parked while the others open, and the run then exits 1.

#### Scenario: Unpark one
- **WHEN** the operator runs `forgectl resume unpark <id>`
- **THEN** a tab opens in that session's working directory

#### Scenario: One folder is gone
- **WHEN** the operator runs `forgectl resume unpark --all` and one parked session's folder was deleted
- **THEN** the other sessions open, that one stays parked, and the exit code is 1

## REMOVED Requirements

### Requirement: Snapshot never fails a turn
**Reason**: Active Stop-hook snapshotting is retired and replaced by the hidden exit-0 compatibility stub requirement (`Legacy snapshot stub never fails a turn`).
**Migration**: Remove `forgectl resume snapshot` from `~/.claude/settings.json` Stop hooks at convenience; existing hooks continue exiting 0 silently.

### Requirement: Task restore never overwrites
**Reason**: Claude Code retains per-session task JSON files across normal session exits and persists `/rename` titles in transcripts, so forgectl's task-rescue snapshot store and write-back are retired.
**Migration**: None; Claude Code manages `~/.claude/tasks/` directly.

### Requirement: Snapshot store pruning is bounded
**Reason**: The per-session snapshot store is retired, leaving nothing to prune; `FORGECTL_RESUME_NO_PRUNE` is no longer read.
**Migration**: None.

### Requirement: A task the session deleted stays deleted
**Reason**: forgectl no longer snapshots or writes back `~/.claude/tasks/` files.
**Migration**: None.

### Requirement: Park never stops a session it cannot bring back
**Reason**: Replaced by `Park verifies transcript and resume preconditions before stopping` now that park no longer runs a pre-stop task snapshot capture.
**Migration**: None.
