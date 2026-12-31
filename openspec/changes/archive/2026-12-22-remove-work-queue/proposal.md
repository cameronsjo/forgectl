## Why

Workers are started by hand or by a coordinator session with `surface launch --worktree`. The background work queue, the GitHub intake that filled it and the policy merge that landed its pull requests are not used, and together they are the largest part of the `surface` group. They go.

## What Changes

- **BREAKING** `surface enqueue`, `dequeue`, `queue`, `drain` (every subcommand, and the hidden `_drain`), `intake`, `merge`, `audit` and `merge-machine` are removed. Each is now an unknown command.
- **BREAKING** `[surface.drain]`, `[surface.intake]` and `[surface.merge]` are no longer read. A file that still has them loads, whatever they hold. `mode = "auto"` goes with them, so no forgectl command merges a worker's pull request.
- **BREAKING** `surface status` keeps the pull request, its checks, its review markers and the cost. `--json` loses `policy`. Markers are the ones posted by the account `gh` is authenticated as, now that `marker_author_id` is gone. A recorded repository whose id changed on GitHub exits 1.
- **BREAKING** `surface usage` takes one worker's name. `--days`, and the `usage-daily.jsonl` file it summed, go.
- **BREAKING** `attention list` has no `drain` row, and `--json` has no `sources.drain`. Every other source keeps its key and meaning.
- **BREAKING** `surface prune` covers ledger rows and leftover status cache entries. `--json` loses `usage`, the `queue` kind and `cost_usd`.
- `surface prune` asks hc whether a closed row's terminal is gone. It asked herdr through an adapter that no longer exists, so it never removed a ledger row.
- The refusal inside a worker stays on `surface launch`, `brief`, `close` and `forget`. It reads `FORGECTL_DRAIN_WORKER`, which every worker launch sets.
- Files the queue left under the state directory are not read, changed or removed.

## Impact

- Surfaces: the `surface` group, `attention list --json`, `doctor`'s `notifications` detail, `forgectl init`'s `[surface]` template.
- Docs: `docs/herdr.md`, `docs/configuration.md`, `docs/status-vocabulary.md`, `docs/commands/attention.md`, `docs/README.md`, ADR-0010 and ADR-0011. The README roster and the bundled skill never named the removed commands.
- Open changes that planned on the queue are edited: `worker-github-app`, `notch-surface`, `clickable-notifications` and `hc-worker-lifecycle`.
- Related: cameronsjo/forgectl#1500, cameronsjo/forgectl#1309.
