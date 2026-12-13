## ADDED Requirements

### Requirement: Warn on a TTY item's stdin redirect
When a script queued as a TTY item redirects a command's stdin from `/dev/tty`, `desk add` SHALL print a `warning:` line on stderr (an entry in `warnings` with `--json`). It MUST name the line in the caller's file, say the item already has a terminal, and say to drop the redirect unless the script replaced stdin there. The warning MUST NOT refuse the item or change its bytes, sha256 or exit code.

#### Scenario: Redirect on a command
- **WHEN** an agent runs `desk add ./login.sh --tty` and line 2 of the file is `bun login < /dev/tty`
- **THEN** stderr carries a `warning:` line that names line 2 and says to drop the redirect
- **AND** the item is queued and the exit code is 0

#### Scenario: Prompt inside a read loop
- **WHEN** a TTY item's script runs `read -r ok < /dev/tty` inside `while read -r f; do …; done < list.txt`
- **THEN** the warning says to keep the redirect where a pipe, a loop's input or `exec` replaced stdin

### Requirement: No warning without a redirected command
`desk add` MUST NOT print the stdin redirect warning for a presence check that runs no command (`: < /dev/tty`), a comment, quoted text, or a script that is not a TTY item.

#### Scenario: Presence check
- **WHEN** the only redirect in a TTY item's script is `: < /dev/tty`
- **THEN** `add` queues the item and prints no such warning

#### Scenario: Not a TTY item
- **WHEN** a script with `bun login < /dev/tty` is queued without `--tty` and carries no `# TTY: yes` line
- **THEN** `add` prints no such warning
