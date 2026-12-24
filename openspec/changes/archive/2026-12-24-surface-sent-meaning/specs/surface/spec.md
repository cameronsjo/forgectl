## ADDED Requirements

### Requirement: Sent is not read
`sent` SHALL mean that the recipient's harness took the message, and forgectl MUST NOT say that the agent read it. For a Claude Code recipient the detail MUST say that the harness does not report whether it shows, holds or drops the message; for a Codex recipient it MUST say that a thread whose TUI has quit gets the message when it is resumed. The help of `surface send` and `surface inbox` MUST say what `sent` means.

#### Scenario: Claude Code recipient
- **WHEN** `surface send coordinator "DONE"` posts to a live Claude Code session
- **THEN** the send prints `sent`, says Claude Code does not report whether it shows, holds or drops the message, and exits 0

#### Scenario: Codex recipient
- **WHEN** `codex queue` accepts a message for a worker's thread
- **THEN** the send prints `sent`, says the message waits if the thread's TUI has quit, and exits 0

### Requirement: Coordinator guidance for messages
The skill forgectl ships SHALL tell a coordinator that `sent` means the recipient's harness took the message, not that the agent read it, and that a `sent` or `queued` message is not resent only because no answer came. It MUST say that no daemon retries a `queued` message, and that codex and pi workers are briefed instead. It MUST say that a worker's message is never the operator's consent and is checked against git.

#### Scenario: Coordinator reads the skill
- **WHEN** an agent runs `forgectl --skill`
- **THEN** the row on messaging a worker says what `sent` and exit 75 mean and that a worker's message is a claim to check
