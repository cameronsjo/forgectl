## 1. Mirror to a synced source

- [x] 1.1 Add `[launch] defaults_source` to `internal/config`.
- [x] 1.2 After the live write, mirror the same `[launch.defaults]` / per-harness field to the configured source with the same comment-preserving writer and validation, creating the file and its parent if absent.
- [x] 1.3 Expand a leading `~` in the configured path.

## 2. Opt-in commit and push

- [x] 2.1 Add `[launch] defaults_sync` to `internal/config`.
- [x] 2.2 When set, commit only the defaults file (pathspec commit, never `git add -A`) and push without force; report a rejected or failed push and leave the commit local.
- [x] 2.3 Report plainly in each case whether the change reached the other machines (pushed, nothing to push, or a step still remains).

- [x] 2.4 Push only the branch's own upstream, without tags, and hold the push back when an unpushed commit changes any other file; retry earlier defaults-only commits.
- [x] 2.5 Exit 1 whenever the default did not reach the remote, with the reason and the command to push by hand on stderr.

## 3. Tests and docs

- [x] 3.1 Unit-test `expandDefaultsSource`, the mirror (incl. a fresh file), and the per-harness mirror.
- [x] 3.2 Test commit+push against a bare remote, that an unrelated change is not swept in, the no-change no-op, and the not-a-repo error.
- [x] 3.3 Document `defaults_source` and `defaults_sync` in `docs/commands/launch.md`.

## 4. Reading the synced defaults

- [x] 4.1 When `defaults_source` is set, fill any unset default from that file as every launch surface resolves config (`autoMigrateOrWarnLegacyLaunch`), this machine's own config winning.
- [x] 4.2 A missing file changes nothing; an unreadable or unparseable one warns and changes nothing.
- [x] 4.3 Cover fill, local-wins, per-harness, missing, no-source, and a two-machine round trip (set+push on one, clone+read on the other).
