## REMOVED Requirements

### Requirement: Policy-gated merge
**Reason**: `surface merge` merged only workers the queue launched, and the queue is removed.
**Migration**: Merge a worker's pull request on GitHub or with `gh pr merge`. A `[surface.merge]` table left in the config file does nothing.

### Requirement: Merge execution guards
**Reason**: `surface merge` is removed, and with it the merge audit file.
**Migration**: None. An existing `merge-audit.jsonl` is left where it is.

### Requirement: Drain events by run
**Reason**: `surface drain` is removed.
**Migration**: Start workers with `surface launch --worktree`. An existing `drain-events.jsonl` is left where it is.

## ADDED Requirements

### Requirement: Removed work queue
`surface enqueue`, `dequeue`, `queue`, `drain`, `intake`, `merge`, `audit` and `merge-machine` MUST fail as unknown commands. A `[surface.drain]`, `[surface.intake]` or `[surface.merge]` table left in the config file MUST NOT make the file fail to load, whatever it holds. No command SHALL read, change or remove the files the queue left in the state directory. No forgectl command SHALL merge a worker's pull request.

#### Scenario: Removed command
- **WHEN** the user runs `forgectl surface drain start`
- **THEN** it exits 2 naming an unknown command, and nothing starts

#### Scenario: Old config table with a bad value
- **WHEN** the config file has `[surface.drain]` with `cap = 999` and `[surface.merge]` with `mode = "auto"`
- **THEN** the file loads, its other tables apply, and nothing merges

### Requirement: Workers do not drive workers
Every worker launch SHALL set `FORGECTL_DRAIN_WORKER=1` in the worker's environment, after the allowlist and the profile's env. `surface launch`, `surface brief`, `surface close` and `surface forget` MUST refuse with exit 2, before doing anything, when it is set.

#### Scenario: A worker closes a sibling
- **WHEN** `surface close other` runs with `FORGECTL_DRAIN_WORKER` set
- **THEN** it exits 2 and the sibling's terminal, worktree and ledger row are unchanged

### Requirement: Worker pull request status
`surface status <name>` SHALL show the worker's pull request, its GitHub Actions check runs, its cadence-review markers and its session's cost, and MUST give no verdict on merging it. Only markers posted by the account `gh` is authenticated as SHALL be listed. Exit 0 read, 1 GitHub could not be read, 2 usage or no recorded repository.

#### Scenario: Merged pull request
- **WHEN** the worker's pull request is merged
- **THEN** `--json` reports `pr.state` `MERGED` with its checks and markers, no `policy` key, and exit 0

#### Scenario: Marker by another account
- **WHEN** another account posts a review whose first line is a valid marker
- **THEN** it is not in `reviews`

### Requirement: Which pull request is the worker's
`surface status` MUST find the pull request by the worker's branch on the repository recorded at launch, not a fork's, by the account `gh` is authenticated as, and created since the launch started. More than one open one SHALL be reported as none, with the reason. Every read MUST be bound to one head commit.

#### Scenario: Earlier launch of the same name
- **WHEN** the branch's only pull request was created before this launch started
- **THEN** `pr` is null and `notes` says why

#### Scenario: Repository id changed
- **WHEN** GitHub gives the recorded repository name another id
- **THEN** `surface status` exits 1

### Requirement: Worker usage
`surface usage <name>` SHALL price that worker's session from the transcript its ledger row records, asking nothing of GitHub. Exit 0 priced, 1 not priced with the reason, 2 usage, including no name.

#### Scenario: No name
- **WHEN** `surface usage` runs with no worker name
- **THEN** it exits 2 saying to give one

### Requirement: Ledger prune
`surface prune` SHALL remove a `closed` row only when it is older than `--older-than`, its worktree is proven gone, and hc says its terminal is gone or finished, it names a host forgectl no longer supports, or it recorded no terminal and its launch recorded a failure. Otherwise the row MUST stay and the output MUST say why. hc SHALL be asked only about a row that would go otherwise. `--dry-run` MUST remove nothing.

#### Scenario: Launch never finished
- **WHEN** a closed row past the cutoff recorded no terminal and no launch failure
- **THEN** the row stays, with a reason naming `surface forget`

#### Scenario: Terminal gone
- **WHEN** a closed row past the cutoff names an hc terminal hc no longer has, and its worktree is gone
- **THEN** the row is removed

#### Scenario: Address handed out again
- **WHEN** the row's recorded hc address now holds a terminal created at another time
- **THEN** the row is removed

#### Scenario: hc does not answer
- **WHEN** hc is not on `PATH`, or its core cannot be read
- **THEN** the row stays, with a reason saying hc did not answer

#### Scenario: Unsupported host
- **WHEN** a closed row past the cutoff names a tmux, herdr, cmux or Rex terminal and its worktree is gone
- **THEN** the row is removed without asking hc

### Requirement: Prune worktree proof
A worktree is proven gone only when the ledger's repository directory exists, nothing is at the worktree's path and git no longer lists it. A row that recorded no path MUST be judged by the path forgectl uses for its name. `surface prune` MUST NOT remove a worktree.

#### Scenario: Worktree not proven gone
- **WHEN** a closed row past the cutoff has a worktree that git still lists or that exists on disk, or its repository directory is missing
- **THEN** the row stays, with the reason
