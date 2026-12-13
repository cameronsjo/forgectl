## ADDED Requirements

### Requirement: Warn on a TTY item's stdin redirect
When a script queued as a TTY item redirects a command's stdin from `/dev/tty`, `desk add` SHALL print a `warning:` line on stderr (an entry in `warnings` with `--json`) that names the line in the caller's file, says the item already has a terminal, and says to drop the redirect unless the script replaced stdin there (a pipe, a loop's input, `exec`). The warning MUST NOT refuse the item or change its bytes, its sha256 or the exit code. A presence check that runs no command (`: < /dev/tty`), a comment, quoted text and a script that is not a TTY item MUST NOT warn.

#### Scenario: Redirect on a command
- **WHEN** an agent runs `desk add ./login.sh --tty` and line 2 of the file is `bun login < /dev/tty`
- **THEN** stderr carries a `warning:` line that names line 2 and says to drop the redirect
- **AND** the item is queued and the exit code is 0

#### Scenario: Presence check
- **WHEN** the only redirect in a TTY item's script is `: < /dev/tty`
- **THEN** `add` queues the item and prints no such warning

#### Scenario: Not a TTY item
- **WHEN** a script with `bun login < /dev/tty` is queued without `--tty` and carries no `# TTY: yes` line
- **THEN** `add` prints no such warning
