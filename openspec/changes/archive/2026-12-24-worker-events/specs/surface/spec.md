## MODIFIED Requirements

### Requirement: Claude workers report their turns
A claude worker launched from a Claude session SHALL run `forgectl surface event --harness claude` when a prompt is submitted, a turn stops or fails, or a permission or MCP dialog waits, through hooks in its `--settings` that name the launching forgectl by absolute path. The operator's own hooks MUST still run. A worker with no coordinator, and a codex or pi worker, MUST get no such hook. A path that cannot be quoted for a shell SHALL be a note on stderr and no hook.

#### Scenario: Watched worker goes idle
- **WHEN** a coordinator runs `forgectl surface send w1 "next task" --watch` and the claude worker `w1` finishes its turn
- **THEN** the coordinator's inbox gets one notice from forgectl that `w1` is idle

#### Scenario: Worker stops at a permission prompt
- **WHEN** a permission prompt in the claude worker `w1` waits with nobody typing
- **THEN** the worker's state is recorded as waiting, and `--watch` subscriptions stay in place
