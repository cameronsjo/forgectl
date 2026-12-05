## 1. Read-only resolution

- [x] 1.1 Tests first: `ResolveReadTarget` resolves with no repository and from inside a repository for a file outside it, rendering the argument as typed; a file inside the repository still renders repo-relative; a directory is still refused; `ResolveTarget` still refuses a file outside the repository.
- [x] 1.2 Add `ResolveReadTarget` to `internal/env/locate.go`, sharing `ResolveTarget`'s body with containment off.
- [x] 1.3 `env keys` and `env check` resolve through `resolveEnvReadTarget`; CLI tests pin keys and check outside a repository, and set and redact still refusing.

## 2. Docs

- [x] 2.1 Update the `env` help text and `docs/commands/env.md`.
