## Why

The failure object's `code` is meant to separate a call the caller must fix from a run that failed. Many verbs that refuse a call or a missing setup with exit 2 still reported `failed`: `surface list --json` with no `hc` on `PATH`, `desk runs --lens` without a log, `audit secrets` with an unknown `--gitleaks`. `projects list --json` also wrote its notes as lines before the object, so stderr did not parse as JSON. Part of cameronsjo/forgectl#1150.

## What Changes

- A `--json` verb that exits 2 from its own checks reports `usage_error`. Exit statuses do not change.
- `projects list --json` that fails before writing rows puts its notes inside the object's `error`.

## Impact

- `internal/cli` (`json_errors.go`, `usage_exit.go`, `doctor.go`, `projects_list.go`).
- `docs/json-contract.md` and `docs/exit-codes.md`.
