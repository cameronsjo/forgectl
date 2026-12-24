## ADDED Requirements

### Requirement: Sent is not read
`sent` SHALL mean that the recipient's harness took the message, and forgectl MUST NOT say that the agent read it. For a Claude Code recipient the detail MUST say that the harness does not report whether it shows, holds or drops the message; for a Codex recipient it MUST say that a thread whose TUI has quit gets the message when it is resumed. The help of `surface send` and `surface inbox` MUST say what `sent` means.

#### Scenario: Claude Code recipient
- **WHEN** `surface send coordinator "DONE"` posts to a live Claude Code session
- **THEN** the send prints `sent`, says Claude Code does not report whether it shows, holds or drops the message, and exits 0

#### Scenario: Codex recipient
- **WHEN** `codex queue` accepts a message for a worker's thread
- **THEN** the send prints `sent`, says the message waits if the thread's TUI has quit, and exits 0
