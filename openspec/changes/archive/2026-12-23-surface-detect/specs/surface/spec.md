## ADDED Requirements

### Requirement: Surface detection is read-only
`surface detect [--json]` SHALL report, for each surface forgectl launches on, whether its CLI is on `PATH`, whether its server is `running`, `not-running` or `unknown`, the running version and whether that version hosts workers, and whether `surface launch` would accept it. It MUST NOT start, stop or update a server, and MUST NOT run any hc command unless a core already listens. It exits 0 whatever it finds.

#### Scenario: No core running
- **WHEN** `hc` is on `PATH`, no core listens, and `surface detect --json` runs
- **THEN** it reports `server` as `not-running`, runs no hc command, and exits 0

#### Scenario: A path that cannot be checked
- **WHEN** no core answers and a socket path cannot be read
- **THEN** `server` is `unknown`, not `not-running`

### Requirement: Detection verifies the caller
`surface detect` MUST report `caller_inside` true only when the running core confirms the terminal in `HC_TERMINAL_ID` is live and its program is an ancestor of the calling process. Otherwise it SHALL report false with a reason, and MUST NOT print the inherited id as the caller's terminal.

#### Scenario: Inherited variable
- **WHEN** a shell in a tmux server started from an hc terminal runs `surface detect --json` with that terminal's `HC_TERMINAL_ID`
- **THEN** `caller_inside` is false and `caller_reason` says the terminal's program is not an ancestor
