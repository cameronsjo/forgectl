## ADDED Requirements

### Requirement: Codex worker usage
`surface usage <name>` for a codex worker SHALL read the newest interactive codex session started in the worker's worktree since its launch, from `CODEX_HOME/sessions`, and report its tokens and its last turn as `working`, `done`, `failed` or `aborted`; `--turns` SHALL list every turn. Usage MUST read `priced: false`, naming the models. Sessions left out MUST be noted. Exit 0 read, 1 no session found or unreadable, 2 usage, including `--turns` for a worker that is not codex.

#### Scenario: Turn ended
- **WHEN** a codex worker has finished its second turn and `surface usage w1 --json` runs
- **THEN** `last_turn.state` is `done`, with that turn's tokens, and `tokens` holds the session's

#### Scenario: Turn running
- **WHEN** the session file records a turn's start and no end
- **THEN** `last_turn.state` is `working`

#### Scenario: Codex run by the worker
- **WHEN** the worker itself ran `codex exec` in its worktree
- **THEN** that session is not read as the worker's

## MODIFIED Requirements

### Requirement: Worker usage
`surface usage <name>` SHALL price the session of a worker whose ledger row records a transcript, from that transcript. A codex worker's row records none, and the "Codex worker usage" requirement covers it. The command MUST ask nothing of GitHub for any worker. Exit 0 priced, 1 not priced with the reason, 2 usage, including no name.

#### Scenario: No name
- **WHEN** `surface usage` runs with no worker name
- **THEN** it exits 2 saying to give one
