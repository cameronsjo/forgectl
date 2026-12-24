## ADDED Requirements

### Requirement: Single key at a question
`surface keys <name> <key>` SHALL send exactly one key to a launched worker's hc terminal. The key MUST be `esc`, `up`, `down` or `tab`; any other name, `enter` and `space` included, and any text MUST be refused with exit 2 before hc is asked anything. It MUST act only on a worker in the repo's ledger whose terminal passes the same ownership check as `brief`. Exit 0 means hc took the key; exit 1 `refused` sent none; exit 1 `unconfirmed` may have.

#### Scenario: Paging a question
- **WHEN** a worker is stopped at a question dialog with two questions and `surface keys w tab` runs
- **THEN** hc gets the one key `tab` for that terminal and the command exits 0

#### Scenario: A key that picks an option
- **WHEN** `surface keys w enter` runs
- **THEN** it exits 2 naming the four keys, and hc is not called

#### Scenario: A terminal forgectl did not launch
- **WHEN** the name is not in the ledger, or the terminal at the recorded address has another owner label or creation time
- **THEN** no key is sent

### Requirement: Keys wait for briefs
`surface keys` SHALL run under the worker's brief lock, and MUST keep it for one second after an `esc` that may have arrived.

#### Scenario: A brief right after an esc
- **WHEN** `surface brief w "…"` starts while `surface keys w esc` is finishing
- **THEN** the brief's own Escape goes out at least one second after that `esc`

### Requirement: Keys never answer a permission or trust dialog
`surface keys` SHALL send a key only when hc reports the worker `blocked` and the visible screen ends in Claude Code's question dialog with every option in view and, on the page shown, no option picked and no answer typed. The screen MUST be matched against that dialog's own rows, built into the binary, never accepted for failing to match a known permission dialog.

#### Scenario: Permission prompt showing
- **WHEN** the worker's screen shows a permission prompt, a folder-trust, plan-approval or MCP server dialog
- **THEN** `surface keys` exits 1 `refused` and sends no key

#### Scenario: A permission prompt that quotes a question
- **WHEN** a permission prompt shows a command whose text draws a question dialog
- **THEN** the key is refused, because the screen ends in the permission prompt's footer

#### Scenario: A person is answering
- **WHEN** the page shown has a picked option, text in its free-text row, or an option scrolled out of view
- **THEN** the key is refused and the answer is left alone

#### Scenario: Codex or pi worker
- **WHEN** the worker runs codex or pi
- **THEN** the key is refused

### Requirement: A late dialog is never approved
The screen read MUST be the last hc call before the key, and no key `surface keys` accepts may approve a permission, folder-trust or MCP server dialog.

#### Scenario: A permission prompt replaces the question after the read
- **WHEN** a permission prompt is drawn between the screen read and the key
- **THEN** `up`, `down` and `tab` leave it open, `esc` declines it, and none approves it

## MODIFIED Requirements

### Requirement: Workers do not drive workers
Every worker launch SHALL set `FORGECTL_DRAIN_WORKER=1` in the worker's environment, after the allowlist and the profile's env. `surface launch`, `surface brief`, `surface keys`, `surface close` and `surface forget` MUST refuse with exit 2, before doing anything, when it is set.

#### Scenario: A worker closes a sibling
- **WHEN** `surface close other` runs with `FORGECTL_DRAIN_WORKER` set
- **THEN** it exits 2 and the sibling's terminal, worktree and ledger row are unchanged
