## Why

The review of the pi folder-trust preflight (forgectl#1600) left five follow-ups. Two change behavior: a pi worker missed a `.agents/skills` that pi finds on its walk up from the worktree, and the printed fix could run a bare `pi` that a `PI_CODING_AGENT_DIR` exported in the operator's shell points at another account.

Tracking: CAM-2528.

## What Changes

- A pi worker's `.agents/skills` walk starts at `<repo>/.claude/worktrees`, where pi starts from the worktree, so one in `.claude/worktrees` or `.claude` makes the launch refuse as well.
- The pi refusal always prints `PI_CODING_AGENT_DIR=<agent dir> pi`, the default agent dir included.
- `docs/herdr.md` says the pi worker's ref check is conservative, and says what a plain codex launch accepts (an entry for the launch directory or its repository root; the launch directory outside a repository).
- A `runWorkerSteps`-level test pins that a base re-check refusal leaves a failed ledger row and no worktree.

## Capabilities

### Modified Capabilities

- `surface`: the folder trust preflight's pi worker walk and pi fix command.

## Impact

- `internal/cli/surface_trust_pi.go`, `internal/cli/surface_trust.go`, `internal/cli/surface_worker.go`, their tests, `docs/herdr.md`.
