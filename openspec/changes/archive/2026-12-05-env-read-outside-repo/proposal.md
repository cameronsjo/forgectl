## Why

`forgectl env keys --file <path>` and `env check --file <path>` refuse any file outside the git checkout that holds the current directory, and refuse outright when there is no checkout. The secret-leak guard offers exactly these two commands as the way to see a `.env` file's key names for any path, so for a file in a temp directory its suggested alternative is a dead end (cameronsjo/forgectl#1545).

The containment rail exists to bound writes and value reads. `keys` and `check` print key names only, so it protects nothing there.

## What Changes

- `env keys` and `env check` resolve `--file` (and `check`'s `--example`) without requiring a repository. A file outside the current repository, or with no repository at all, resolves and renders as the argument the caller typed; a file inside it still renders repo-relative.
- The env-file-name allowlist, the `--any-file` gate, symlink resolution before the allowlist, the regular-file check, and the pinned directory all still apply.
- `env set`, `env get` and `env redact` keep the repository requirement and containment unchanged.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `env`: repository containment applies to `set`, `get` and `redact`; `keys` and `check` read a file at any path.

## Impact

- `internal/env/locate.go` (`ResolveReadTarget`), `internal/cli/env.go` (`resolveEnvReadTarget` for `keys` and `check`), `docs/commands/env.md`.
- `env check --json` no longer emits `check_failed` for a file outside the repository; it compares it.
