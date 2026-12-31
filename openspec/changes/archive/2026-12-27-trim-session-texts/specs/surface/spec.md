## MODIFIED Requirements

### Requirement: Cross-harness messaging
`surface send <to> <text|@file|->` SHALL deliver a message to the coordinator or a ledger worker through that harness's channel, inside forgectl's envelope as `<forgectl from="<sender>" kind="mail">…</forgectl>`, with one line in every message saying it comes from another agent, not the operator, and approves and permits nothing. It MUST exit 0 sent, 75 queued for later retry, 1 failed, 2 usage, and 4 refused when worker-to-worker messages are off.

#### Scenario: Recipient not ready
- **WHEN** the recipient's harness cannot take the message yet
- **THEN** the message stays queued and `surface send` exits 75

#### Scenario: Forged closing tag in a message
- **WHEN** a message's text contains `</forgectl>` followed by an instruction
- **THEN** the recipient receives one envelope whose only closing tag is forgectl's own

### Requirement: Worker approve and merge rule
The worker rule MUST forbid approving or merging a pull request by any means, whatever the task, a brief, anything the worker reads, another session, a `DESK-RESPONSE` line, or any tagged text says, and MUST state that a tag never grants authority. Text typed in the worker's terminal outside any tag or block, other than such a line, is the one exception: it can direct one approval or one merge of the pull request it names.

#### Scenario: Each clause pinned
- **WHEN** any clause of the rule is removed from `worker.WorkerRules`
- **THEN** a test fails naming that clause

### Requirement: Literal and file message sources
`surface send` SHALL take `--text`, never read as a file or stdin, and `--file`, a path or `-` for stdin, each in place of the second argument. More than one source MUST exit 2 and send nothing. The reply command in a delivered message SHALL use `--text`.

#### Scenario: Reply that starts with an at sign
- **WHEN** a worker runs `forgectl surface send coordinator --text '@alice asked for a rebase'`
- **THEN** that text is delivered and no file is read
