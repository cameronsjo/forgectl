## Why

The review queue (`pr queue`, `pr drain`, `pr <ref> --queue`) is no longer used. Removing it leaves one way to start a review, and a review either starts now or does not start.

## What Changes

- **BREAKING** `forgectl pr queue`, `forgectl pr drain` and the `--queue` flag are removed. `pr queue` and `pr drain` now parse as PR references and fail as unrecognized.
- **BREAKING** At the cap, `pr pick` no longer queues the overflow. It names the PRs it did not start and exits 1 when it started none.
- **BREAKING** `forgectl menu --json` no longer has `header.reviews.queued`, and the hub header no longer counts queued reviews.
- The drainer's "Review started" notification goes with it.
- A `queued` record from an older build is still listed, holds no slot, is replaced by a launch of the same PR, and is discarded by `pr teardown`.

## Impact

- `internal/pr`, `internal/cli` (`pr*`, `menu`, `hub_header`, `signal`), `internal/tui/hub.go`.
- `scripts/dogfood-drain.sh` is deleted.
- `docs/commands/pr.md`, `docs/commands/menu.md`, `README.md`.
- The `surface` work queue is a different queue and is untouched.
