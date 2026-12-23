## ADDED Requirements

### Requirement: One waiting count on the dashboard
The dashboard SHALL count waiting items once, in its header, with the mark the queue rows give a waiting item. The header MUST NOT show the forgectl version or the host name; it SHALL show the desk directory.

#### Scenario: Items wait while others run
- **WHEN** three items wait and two run
- **THEN** the header reads `desk ◌ 3 waiting`, the queue panel's tab reads `● 2 running`, and `3 waiting` appears nowhere else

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

### Requirement: Desk ui offers what the row takes
The `desk ui` footer SHALL list a response key only when the selected ask is open and allows that kind. A script SHALL be named as the dashboard names it.

#### Scenario: Ask that allows only a reply
- **WHEN** the selected ask allows only `reply`
- **THEN** the footer lists `r reply` and none of `d done`, `l link` and `s snooze`

### Requirement: Desk ui steps
`desk ui` SHALL draw bold prose in an ask's steps without its `**` marks, and a link as its text followed by its URL. Every other line and mark, code fences, bullets and headings included, MUST be drawn as written, and no line may be left out.

#### Scenario: Bold and code
- **WHEN** a step reads ``Create a **publish** token named `NPM_TOKEN` ``
- **THEN** it is drawn as ``Create a publish token named `NPM_TOKEN` ``

#### Scenario: Stars in a command
- **WHEN** a step reads `rm -rf build/**/cache/**`
- **THEN** it is drawn unchanged
