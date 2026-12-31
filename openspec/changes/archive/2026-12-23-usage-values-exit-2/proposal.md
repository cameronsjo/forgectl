## Why

ADR-0015 pairs the `usage_error` code with exit 2, or with exit 1 in the four listed exceptions. `review`, `projects list`, `status` and `menu` reported `usage_error` and exited 1 for values they refuse themselves, so a typo read as a failed run. Part of cameronsjo/forgectl#1150.

## What Changes

- **BREAKING** `review` and `projects list` exit 2 for a negative `--limit`, an unknown `--fields` name, and `--fields` without `--json`.
- **BREAKING** `status` exits 2 for a negative `--limit`, a `--timeout` of zero or less, `--limit` with `--tui`, and `--tui` with `--json` or `--strict`. Under `--json` the last two report `usage_error` where they reported `failed`.
- **BREAKING** `menu <group>` exits 2 for a name that is neither a command nor an area.

## Impact

- `internal/cli` (`list_bound.go`, `review_list.go`, `projects_list.go`, `status.go`).
- `docs/exit-codes.md` and the `status`, `menu` and `projects-and-review` command pages.
