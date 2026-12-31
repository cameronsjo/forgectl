## ADDED Requirements

### Requirement: Surface launch of a declared harness
A plain `surface launch` SHALL accept a harness declared in `[launch.harnesses]`, from the profile or `--harness`. forgectl MUST NOT stamp an `agent.kind` label for it, and MUST NOT check folder trust for it. A binary found on `PATH` still needs `--allow-path-binary`.

#### Scenario: Override names a declared harness
- **WHEN** `agy` is declared with a `bin` and the operator runs `forgectl surface launch . --surface hc --harness agy`
- **THEN** the terminal starts `agy` with its own mapped posture

#### Scenario: Worker refused
- **WHEN** the same command adds `--worktree feat/x`
- **THEN** it is refused and no worktree or ledger row is created
