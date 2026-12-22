## MODIFIED Requirements

### Requirement: Session listing reflects observed state
`pr list` SHALL print tab-separated ref, creation time, breadcrumb, status (`live`, `finished`, `terminal gone`, `workspace missing`, `?`), phase, repair reason, note, and hc address, so the breadcrumb stays field 3. `--json` SHALL carry the same. A review its host cannot tell about SHALL show `?` and MUST NOT change another row. It MUST NOT start a herdr-core. Unreadable records SHALL be counted on stderr with exit 0; a command that counts records MUST refuse while one exists.

#### Scenario: Review from an older version
- **WHEN** an older forgectl started a review in tmux
- **THEN** its status is `?`, never `live` or `terminal gone`, and its note says who started it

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

### Requirement: Reviews an older forgectl started
A review an earlier version started in tmux SHALL be listed with the note `started by an older forgectl` and the status `?`. It MUST NOT hold a slot, block a launch, hide another review, or be called running or gone. `pr attach`, `teardown`, `cleanup` and `repair` (`--prune` included) MUST refuse it, change neither its record nor its workspace, and say this build cannot see tmux and how to finish it.

#### Scenario: Teardown after an upgrade
- **WHEN** a record an older version wrote names a tmux window and the operator runs `forgectl pr teardown <breadcrumb>`
- **THEN** it exits non-zero, and the record and the workspace are unchanged
- **AND** the message names both ways out: the release that started it, or closing its window by hand and then deleting the record and workspace it names

#### Scenario: Launch beside an older review
- **WHEN** the cap is one, the only record is a review an older version started in tmux, and the operator starts a review of the same PR
- **THEN** the review starts, and the older record is kept

#### Scenario: Cleanup of a day with an older review
- **WHEN** `pr cleanup <date>` covers a review an older version started and one this version started
- **THEN** the newer one is ended and removed, the older one is named on stderr as refused, and the command exits non-zero

#### Scenario: Record that never started its review
- **WHEN** a record an older version wrote stopped before its review was started
- **THEN** `pr teardown` removes it and its workspace

## REMOVED Requirements

### Requirement: Teardown refuses rather than guesses
**Reason**: forgectl no longer asks tmux about a review, so a tmux that does not answer is not a case any more. Every other scenario carries over.
**Migration**: Finish or tear down a review an older version started in tmux with that version (Reviews an older forgectl started).

## ADDED Requirements

### Requirement: Teardown removes only what is proven over
`pr teardown <breadcrumb>` and `pr cleanup <date>` SHALL end the review, finished or not and with or without its workspace, under the lifecycle lock within 3 seconds, then remove the workspace. Unless its host proves the review over, teardown MUST remove nothing, park the record in `needs-repair` with a reason and its recorded identity, and exit non-zero. A record that changed underneath it MUST be refused and left in place.

#### Scenario: What proves a review over
- **WHEN** the recorded core answers and holds no terminal at the recorded address, or one created at another time
- **THEN** the review is gone, and the workspace and record are removed

#### Scenario: What proves nothing
- **WHEN** a different core answers, the ownership label changed, the recorded identity is unreadable, or more than one terminal matches
- **THEN** nothing is removed and the record is parked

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
