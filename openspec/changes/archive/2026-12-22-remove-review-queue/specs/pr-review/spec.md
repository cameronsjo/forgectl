## ADDED Requirements

### Requirement: Older queued records
A session record in the `queued` phase, written by an earlier version, SHALL be listed by `pr list`, MUST NOT hold a slot or block a launch, and SHALL be discarded by `pr teardown`. Launching the same ref MUST replace it, so that no second record exists for the ref.

#### Scenario: Launch of a queued PR
- **WHEN** a `queued` record exists for `owner/repo#42` and the operator runs `forgectl pr owner/repo#42`
- **THEN** the review starts and exactly one record exists for that ref

## MODIFIED Requirements

### Requirement: Concurrency cap on every launch path
`[pr] max_concurrent` (default 4; `<= 0` means 4) SHALL govern `pr <ref>`, `pr local`, and `pr pick`. Records in `preparing`, `prepared`, `launching`, and `active` SHALL hold a slot; `needs-repair` MUST NOT. At the cap, `pr <ref>` and `pr local` MUST refuse with nothing prepared. `pr pick` SHALL launch what fits, name each PR it did not start, exit 0 when it started at least one review, and exit 1 when it had PRs to start and started none.

#### Scenario: Cap reached
- **WHEN** 4 reviews hold slots and the operator runs `forgectl pr owner/repo#42`
- **THEN** it prints `review cap reached (max 4, 4 running)` with the list and config hints and creates no workspace

#### Scenario: Pick past the cap
- **WHEN** one slot is free and the operator picks three PRs
- **THEN** one review launches, the other two are named as not started, and `pr pick` exits 0

#### Scenario: Pick with no free slot
- **WHEN** no slot is free and the operator picks a PR
- **THEN** `pr pick` names it as not started, writes no record, and exits 1

### Requirement: Offline local review and findings reclaim
`pr local [path]` SHALL review the committed HEAD of a local repo in a clean-room worktree with no network CLI and one writable findings dir under the findings store. `pr findings cleanup` SHALL be a dry run unless `--apply`, default `--older-than` to 720h, never offer a dir whose owning session record still exists, and MUST refuse when the store is not owned by the operator or is group- or world-writable.

#### Scenario: Dry-run cleanup
- **WHEN** the operator runs `forgectl pr findings cleanup`
- **THEN** reclaimable findings dirs are listed and none is removed

#### Scenario: Running review's findings
- **WHEN** a findings dir's owner marker names a session record that still exists
- **THEN** cleanup does not offer it, even at `--older-than 0`

## REMOVED Requirements

### Requirement: Queue drainer
**Reason**: The review queue is removed; a review either starts now or does not start.
**Migration**: Run `forgectl pr <ref>` when a slot is free. Discard a leftover `queued` record with `forgectl pr teardown <breadcrumb>`.
