## ADDED Requirements

### Requirement: Reviews run on herdr-core
Every review SHALL start in a herdr-core (`hc`) terminal that outlives the launching command, has no parent terminal, and types no notes into another. The reviewer's command line and environment MUST NOT appear on any `hc` command line.

#### Scenario: Launching terminal closes
- **WHEN** a review is running and the terminal that launched it is closed
- **THEN** the review keeps running

### Requirement: Reviewer environment
The reviewer's environment SHALL be the calling shell's, with the review's settings applied and then its removals. It MUST NOT name the Claude Code, Codex, pi, herdr-core, herdr, cmux, tmux, Rex or forgectl session it was launched from, or point git at another repository or change what git reads there; `GIT_CONFIG_GLOBAL` is kept on purpose. The Claude reviewer SHALL keep the caller's model provider and login variables. A review setting MUST win over any kept variable.

#### Scenario: Token in the calling shell
- **WHEN** `GH_TOKEN` is set in the shell that runs `forgectl pr owner/repo#42` for a github.com PR
- **THEN** the reviewer has that `GH_TOKEN`, and no `hc` command line contains it

#### Scenario: Launch from a git alias
- **WHEN** `forgectl pr owner/repo#42` runs with `GIT_DIR` set to another repository
- **THEN** the reviewer's environment holds no `GIT_DIR`

#### Scenario: Operator's own git configuration
- **WHEN** `GIT_CONFIG_GLOBAL` is set in the calling shell
- **THEN** the reviewer has it, because it names the operator's own file and not one from the PR

#### Scenario: Launch from an hc terminal
- **WHEN** the calling shell holds `OSC7577_TOKEN`, `HC_SESSION` and `FORGECTL_SESSIONS_DSN`
- **THEN** the review starts on the core `HC_SESSION` selects, and the reviewer has none of the three

#### Scenario: Foundry configured through variables
- **WHEN** `CLAUDE_CODE_USE_FOUNDRY` is set in the calling shell
- **THEN** the Claude reviewer has it

### Requirement: Attaching to a review
For a running review, `pr attach` SHALL run `hc attach` in the current terminal and MUST refuse without one. For a finished review it SHALL print the whole text the reviewer wrote, with control characters escaped, on or off a terminal.

#### Scenario: Attach off a terminal
- **WHEN** `forgectl pr attach <breadcrumb>` runs on a running review with stdout piped
- **THEN** it exits non-zero and names the `hc attach` command to run

#### Scenario: Attach to a finished review
- **WHEN** a finished review wrote more than one screen and the operator runs `forgectl pr attach <breadcrumb>`
- **THEN** its text is printed from the start, and `hc attach` is not run

### Requirement: Reviews an older forgectl started
A review an earlier version started in tmux SHALL be listed with the note `started by an older forgectl`, SHALL hold a slot while its window is live, and SHALL be ended by `pr teardown`. forgectl MUST NOT start a review in tmux, and MUST NOT run tmux for reviews while no such record exists. An unreadable tmux MUST NOT block a new review; each such record then counts as running.

#### Scenario: Teardown after an upgrade
- **WHEN** a record an older version wrote names a live tmux window and the operator runs `forgectl pr teardown <breadcrumb>`
- **THEN** the window is killed, and the workspace and the record are removed

### Requirement: Herdr-core check before a launch and verification after
Before any workspace exists, forgectl MUST check that `hc` is on `PATH` and that herdr-core answers, and refuse otherwise, naming how to fix it and creating no clean room, record, or terminal. After dispatch it SHALL wait eight seconds, list reviews once, and report any that already stopped; an unreadable herdr-core MUST NOT be reported as a stopped review. `--no-verify` SHALL skip only that wait and check.

#### Scenario: herdr-core is not installed
- **WHEN** `hc` is not on `PATH` and the operator runs `forgectl pr owner/repo#42`
- **THEN** the launch is refused with a message that says to install herdr-core, and nothing is created


## REMOVED Requirements

### Requirement: Dispatch capability floor and verification
**Reason**: Reviews no longer start in tmux, so there is no tmux version to check.
**Migration**: Install herdr-core. "Herdr-core check before a launch and verification after" keeps the delayed check and `--no-verify`.

## MODIFIED Requirements

### Requirement: Ref resolution and dry run
`forgectl pr <ref>` SHALL accept `owner/repo#N`, a PR URL, or a bare `N` resolved from the checkout's remote. `--dry-run` SHALL resolve the PR and print the plan (ref, head, agent) and MUST create no workspace, terminal, or breadcrumb.

#### Scenario: Dry run of a PR
- **WHEN** the operator runs `forgectl pr owner/repo#42 --dry-run`
- **THEN** the head ref, head oid, and agent are printed
- **AND** no workspace, hc terminal, or session record exists afterwards

### Requirement: PR host pin in the review window
Each PR SHALL be viewed, cloned, and reviewed on its own host: the configured `[github] host` for `owner/repo#N` or a listed row, a pasted URL's host, or the checkout remote's host for a bare `N`. The review MUST carry `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` empty, and on a non-github.com host MUST also empty `GH_TOKEN`, `GITHUB_TOKEN` and set `GH_HOST` to that host. A launch env URL carrying userinfo or a query string MUST be refused.

#### Scenario: Pasted enterprise URL
- **WHEN** the operator reviews `https://ghe.example.com/o/r/pull/7` with `GH_TOKEN` exported
- **THEN** the review targets `ghe.example.com` with every gh token variable empty

### Requirement: Concurrency cap on every launch path
`[pr] max_concurrent` (default 4; `<= 0` means 4) SHALL govern `pr <ref>`, `pr local`, and `pr pick`. A review being prepared, launched or running, or one its host cannot tell about, SHALL hold a slot; a finished or `needs-repair` one MUST NOT unless it is seen running. At the cap, `pr <ref>` and `pr local` MUST refuse with nothing prepared. `pr pick` SHALL launch what fits, name each PR it did not start, exit 0 when it started any, and exit 1 when it started none.

#### Scenario: Cap reached
- **WHEN** 4 reviews hold slots and the operator runs `forgectl pr owner/repo#42`
- **THEN** it prints `review cap reached (max 4, 4 running)` with the list and config hints and creates no workspace

#### Scenario: Finished reviews
- **WHEN** 4 reviews have finished, none is torn down, and the cap is 4
- **THEN** four slots are free

#### Scenario: Another machine's terminals
- **WHEN** `hc ls` lists a review terminal on a connected machine that cannot be read
- **THEN** it holds no slot here and blocks no teardown

#### Scenario: Pick past the cap
- **WHEN** one slot is free and the operator picks three PRs
- **THEN** one review launches, the other two are named as not started, and `pr pick` exits 0

#### Scenario: Pick with no free slot
- **WHEN** no slot is free and the operator picks a PR
- **THEN** `pr pick` names it as not started, writes no record, and exits 1

### Requirement: Session listing reflects observed state
`pr list` SHALL print tab-separated ref, creation time, breadcrumb, status (`live`, `finished`, `terminal gone`, `workspace missing`, `?`), phase, repair reason, note, and hc address, so the breadcrumb stays field 3. `--json` SHALL carry the same. A review its host cannot tell about SHALL show `?` and MUST NOT change another row. It MUST NOT start a herdr-core. Unreadable records SHALL be counted on stderr with exit 0; a command that counts records MUST refuse while one exists.

#### Scenario: Review from an older version
- **WHEN** an older forgectl started a review in tmux and its window is gone
- **THEN** its status is `window gone`, or `no tmux server` when tmux has exited, and its note says who started it

#### Scenario: One unreadable review
- **WHEN** one review was started on a core other than the one that answers, and another is running on that one
- **THEN** the first shows `?` and the second shows `live`

#### Scenario: Parked record beside a running review
- **WHEN** a parked record's review is gone and a newer review of the same PR is running
- **THEN** the parked record shows `terminal gone` and the newer one shows `live`

#### Scenario: Shell outside hc
- **WHEN** a core is running and `pr list` runs in a shell that is not an hc terminal
- **THEN** the core is found and a running review shows `live`

#### Scenario: Torn session record
- **WHEN** one session record is unreadable
- **THEN** `pr list` exits 0 and prints `1 record(s) could not be read` on stderr
- **AND** `forgectl pr <ref>` refuses to launch until it is settled

### Requirement: Teardown refuses rather than guesses
`pr teardown <breadcrumb>` and `pr cleanup <date>` SHALL end the review, finished or not and with or without its workspace, under the lifecycle lock within 3 seconds, then remove the workspace. Unless its host proves the review over, teardown MUST remove nothing, park the record in `needs-repair` with a reason and its recorded identity, and exit non-zero. A record that changed underneath it MUST be refused and left in place.

#### Scenario: What proves a review over
- **WHEN** the recorded core answers and holds no terminal at the recorded address, or one created at another time
- **THEN** the review is gone, and the workspace and record are removed

#### Scenario: What proves nothing
- **WHEN** a different core answers, the ownership label changed, the recorded identity is unreadable, or more than one terminal matches
- **THEN** nothing is removed and the record is parked

#### Scenario: Wedged tmux
- **WHEN** tmux does not answer within the budget during teardown of a review an older forgectl started
- **THEN** the record is parked in `needs-repair` with a reason starting `window kill timed out (tmux unresponsive)` and the workspace is kept

#### Scenario: Herdr-core does not answer
- **WHEN** `hc` does not answer within the budget during teardown
- **THEN** the record is parked in `needs-repair` with a reason starting `ending the review timed out (herdr-core unresponsive)` and the workspace is kept

#### Scenario: Teardown again after a refusal
- **WHEN** a teardown was refused, the review is still running, and the operator runs teardown again
- **THEN** the review is found by its recorded identity and ended, or the teardown is refused again
- **AND** the record and workspace of a running review are never removed

#### Scenario: Crash during launch
- **WHEN** forgectl dies after the review started and before its terminal was recorded
- **THEN** `pr teardown` finds that terminal and ends it

#### Scenario: Newer review of the same PR
- **WHEN** a parked record and a running review exist for one PR and the operator tears down the parked record
- **THEN** the running review is left alone

### Requirement: Audit trail before every destructive verb
`pr teardown`, `pr cleanup`, `pr findings cleanup --apply`, and every `pr repair --apply` or `--prune` MUST append an intent row to `<sessions dir>/repair.jsonl` before mutating anything and complete it afterwards; a refusal MUST write no row. `pr history [--json]` SHALL show the newest 2000 rows with the writing verb, keeping notes on stderr so `--json` stays a bare array.

#### Scenario: Teardown of a missing workspace
- **WHEN** the operator tears down a session whose workspace is gone
- **THEN** its review is ended if herdr-core still holds it, only the breadcrumb is unlinked, and `pr history` shows an intent row and its completion for it

### Requirement: Repair inspects and settles stuck sessions
`pr repair` with no arguments SHALL list unsettled and unreadable records and exit 1 when anything needs settling, 0 otherwise, in both output shapes. `--apply` MUST take exactly one of `--adopt-window`, `--rollback`, `--forget-if-absent`; `--rollback` and `--forget-if-absent` MUST refuse while the review is live or finished, or its host cannot tell; off a terminal, destructive modes MUST require `--yes`.

#### Scenario: Rollback with a live window
- **WHEN** the operator runs `pr repair <breadcrumb> --apply --rollback` while the review is live
- **THEN** the command refuses and writes no audit row

#### Scenario: Nothing to settle
- **WHEN** no record is unsettled or unreadable
- **THEN** `pr repair` exits 0

### Requirement: Unreadable records are set aside, not deleted
`pr repair <breadcrumb> --apply --forget-if-absent` on an unreadable record SHALL rename it to `<name>.json.unreadable-<timestamp>`, and MUST refuse unless the review a ref in its bytes names is proven gone. Only `pr repair --prune` SHALL unlink set-aside files, aging them by the name stamp (never mtime) against `--older-than` (default 30d, minimum 1h); a file whose stamp is unreadable or before 2025 MUST be kept.

#### Scenario: Unreadable identity
- **WHEN** an unreadable record names a ref and holds a review identity this build cannot parse
- **THEN** the set-aside is refused and the record stays

#### Scenario: Set-aside file with an untrusted stamp
- **WHEN** a set-aside record's name stamp dates to 1970
- **THEN** `pr repair --prune` lists it as undated and keeps it
