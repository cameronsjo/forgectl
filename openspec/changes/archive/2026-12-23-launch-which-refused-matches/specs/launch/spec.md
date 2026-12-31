## ADDED Requirements

### Requirement: launch which shows refused matches
`forgectl launch which` SHALL show each `[[launch.project]]` block that would have applied in the current directory but was refused for a symlink inside a git worktree, and each refused block whose followed path cannot be resolved. `--json` SHALL list them as `refused_matches`, each with the configured `match`, the `symlink`, and the `worktree`, or an `error` when the worktree check failed. The key MUST be absent when no block was refused.

#### Scenario: Refused block
- **WHEN** the repository `~/src/foo` commits `scratch -> ..`, a block matches `~/src/foo/scratch`, and the operator runs `forgectl launch which --json` in `~/src/foo`
- **THEN** `refused_matches` holds one entry naming the match, the symlink and the worktree

#### Scenario: Block that could not apply here
- **WHEN** the same block is configured and the command runs outside `~/src`
- **THEN** the document has no `refused_matches` key
