## Why

Changing a launch default still touches only the machine it runs on: `config.toml` is per-machine and unsynced, so setting a default on one Mac means repeating it on the others. The write command (`launch default set`) exists, but nothing carries the change across machines. This is the "and a synced one" half of "one source in forgectl, generate the rest".

## What Changes

- Add `[launch] defaults_source`: an optional path that `launch default set` ALSO writes the shared `[launch.defaults]` / `[launch.defaults.<harness>]` block to, so a chezmoi-managed copy can sync the defaults across machines. Empty keeps today's per-machine behavior unchanged.
- Add `[launch] defaults_sync`: when true (and `defaults_source` is set), `set` commits just that one file and pushes it, so the change reaches the other machines with no further step.
- The commit stages and commits only the defaults file — never `git add -A`, never another path's staged change — and never force-pushes. The push goes only to the branch's own upstream, with no tags. It is held back while the branch has unpushed commits that change any other file, because a push would send those too. A held-back, rejected or protected push, or a write/commit failure, stops with a message and exit 1 and leaves the commit local, so nothing is lost.
- On every launch (and `launch which`, which the generated harness settings read), forgectl fills any unset default from `defaults_source`, so the pushed value reaches the other machines through the normal dotfiles pull with no config.toml rewrite. This machine's own config wins.
- The mirror and push run after the validated live write to `config.toml`, which is unchanged.

Out of scope, by design:

- Discovering the source path from chezmoi automatically — an explicit config key keeps forgectl decoupled from the dotfiles layout and works with chezmoi absent.
- Opening a pull request when direct pushes to the branch are restricted — forgectl reports the rejection rather than automating a PR.
- The dotfiles `modify_` script that injects the synced block into each machine's `config.toml` while preserving machine-local blocks — that lives in the dotfiles repo, not forgectl.

## Capabilities

### Modified Capabilities

- `launch`: `launch default set` can mirror the shared default to a synced source and, opt-in, commit and push just that file.

## Impact

- `internal/config` (two `[launch]` keys), `internal/cli` (`launch_default.go`, `launch_default_git.go`), `docs/commands/launch.md`.
