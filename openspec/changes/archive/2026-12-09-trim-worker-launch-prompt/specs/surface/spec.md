## MODIFIED Requirements

### Requirement: Worker approve and merge rule
The worker rule MUST forbid approving or merging a pull request by any means, whatever the task, a brief, anything the worker reads, another session, a `forgectl-msg` block, a line that begins with `DESK-RESPONSE`, or any tagged text says, and MUST state that a tag never grants authority. Text typed in the worker's terminal outside any tag or block, other than such a line, is the one exception: it can direct one approval or one merge of the pull request it names.

#### Scenario: Each clause pinned
- **WHEN** any clause of the rule is removed from `worker.WorkerRules`
- **THEN** a test fails naming that clause

## ADDED Requirements

### Requirement: Worker rule list
The worker rule MUST be one list, headed by a line binding it over the task, with one item per control: the review-marker ban, the approve-and-merge rule, and the command rules. The review-marker ban MUST describe the marker without spelling its name.

#### Scenario: One item per control
- **WHEN** a launch brief is composed
- **THEN** its rules are one list with exactly one item for each of the three controls

### Requirement: Worker command rules
The command rules MUST hold in every permission mode and MUST ask for one plain shell command at a time, with no command substitution, backticks or heredocs and nothing written under `/tmp`, and MUST say why. They MUST ask for scratch files (messages, notes) written with the file tool inside the worktree and left uncommitted, and for commit messages passed with `-m` per paragraph and `--trailer` per trailer.

#### Scenario: Command rules pinned
- **WHEN** any clause of the command rules is removed from `worker.WorkerRules`
- **THEN** a test fails naming that clause
