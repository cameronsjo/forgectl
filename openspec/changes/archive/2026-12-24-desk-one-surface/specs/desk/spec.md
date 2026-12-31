## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: Withdrawals are visible
A withdrawal SHALL show with its reason in `desk asks --all`, `desk asks ASK-ID` and the `desk serve` history. Withdrawn asks MUST NOT count against the open-ask limits.

#### Scenario: Limit after withdraw
- **WHEN** an asker is at its open-ask limit and withdraws one ask
- **THEN** its next `desk ask` is recorded

### Requirement: One waiting count on the dashboard
The dashboard SHALL count waiting items once, in its header, with the mark the queue rows give a waiting item, and the open asks beside them. The header MUST NOT show the forgectl version or the host name; it SHALL show the desk directory.

#### Scenario: Items wait while others run
- **WHEN** three items wait and two run
- **THEN** the header reads `desk ◌ 3 waiting`, the queue panel's tab reads `● 2 running`, and `3 waiting` appears nowhere else

#### Scenario: Items and asks
- **WHEN** one item waits and two asks are open
- **THEN** the header reads `desk ◌ 1 waiting · ◇ 2 asks`

## REMOVED Requirements

### Requirement: Desk ui marks every cut
**Reason**: `desk ui` no longer has a view of its own.
**Migration**: The dashboard ends a cut line in `…` and wraps its prompts between choices.

### Requirement: Desk ui offers what the row takes
**Reason**: `desk ui` no longer has a view of its own.
**Migration**: "Dashboard answers an ask" offers only the kinds the ask allows.

### Requirement: Desk ui follows a replaced asks log
**Reason**: `desk ui` no longer has a view of its own.
**Migration**: "Dashboard follows a replaced asks log" keeps the behavior.
