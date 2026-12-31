## ADDED Requirements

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
