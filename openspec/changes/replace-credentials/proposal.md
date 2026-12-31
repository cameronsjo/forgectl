## Why

A repository that keeps its service credentials in SOPS files shows each name in the clear and nothing else about it. To learn what reads one, when it last changed or when it expires, the operator greps templates and Git history. To replace one, the operator edits the encrypted file, opens a pull request, waits, merges, deploys and tests by hand. When another change to the same file merges first, SOPS has rewritten the same lines and the operator starts again.

Cameron asked on 2026-12-27 for one place to see every credential by name and one action to replace it, and picked this as the first version: the list, a replacement from start to finish, and a quick lane in the repository's own CI.

## What Changes

- New verb group `forgectl creds`:
  - bare `creds` opens a screen on a terminal and prints the table elsewhere
  - `creds list [--group <group>] [--json]` and `creds show <name> [--json]`
  - `creds replace <name>` with `--clipboard`, `--pr-only`, `--yes`, `--dry-run` and `--json`
- The repository describes itself in `credential-catalog.yaml` at its root. No forgectl config section.
- The repository brings two scripts, `scripts/creds/verify.sh` and `scripts/creds/deploy.sh`. They hold what only it knows: how to ask a service about a value, and how a deploy finishes.

Surfaces touched: the new verbs, the environment variable `FORGECTL_CREDS_REPO`, and `SOPS_AGE_KEY_FILE`, which `creds replace` points at `~/.config/sops/age/keys.txt` when no age key is configured. No existing verb changes.

## Capabilities

### New Capabilities

- `creds`: listing the credentials in a repository's SOPS files by name, and replacing one.

### Modified Capabilities

None.

## Impact

- Code: new packages `internal/creds` (names, history, the replacement) and `internal/credsui` (the screen), and `internal/cli/creds.go`. It writes through `internal/sops`, unchanged.
- Docs: `docs/commands/creds.md`, the README roster.
- Not in this version: adding and removing a credential, one that needs a change in more than one place, one-time replacement on a schedule, and any store other than SOPS YAML.
