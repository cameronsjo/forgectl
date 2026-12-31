## Why

A `--json` caller cannot tell a typo from missing setup (both report `usage_error`), or a failed run from a service that never answered (both report `failed`). The owner decided on cameronsjo/forgectl#1150 to add a code for each.

## What Changes

- **BREAKING** A verb that fails because a required setting is unset, or a program it runs is not on `PATH`, reports `not_configured` instead of `usage_error` or `failed`.
- **BREAKING** A verb that fails because a configured service did not answer reports `unavailable` instead of `failed`.
- Exit statuses do not change. Exit 5 stays reserved.

`docs/exit-codes.md` lists every failure whose code changes.

## Impact

- `internal/cli` (`json_errors.go`, `sessions.go`, `sweep.go`, `pr_prs.go`, `surface_status.go`, `desk_asks_remote.go`).
- `internal/ghfail`, `internal/review`, `internal/pr`, `internal/sweep` and `internal/sessions` keep the category of a failure in the error they return.
- `docs/json-contract.md`, `docs/exit-codes.md` and an amendment to ADR-0015.
