## Why

`pr dash`, `status` and `projects list` reuse saved GitHub results for a fixed time: a minute for pull requests, five for repositories. An operator who polls from many panes, or who wants fresher rows, can only pass `--refresh` on every run. cameronsjo/forgectl#1299 asked for lifetimes per query kind in `config.toml`, and the first change left them to a follow-up.

## What Changes

- New `[github_cache]` section with `pr_ttl_seconds` (default 60) and `repo_ttl_seconds` (default 300).
- A value outside 1 to 86400 is refused when the file loads, like an unknown `log_level`: verbs exit 2 and name the key. 0 is refused too, since it could mean either "the default" or "never reuse".
- `forgectl init` scaffolds the section, and `forgectl config` shows it.

Not included: the saved login's lifetime. The login is part of what an entry is keyed on and is never shown.

The section is not part of `[github]`, which is pinned to the host alone because it decides where a credential goes.

## Capabilities

### Modified Capabilities
- `github-cache`: how long a result is reused.

## Impact

`internal/config`, `internal/ghcache`, `internal/cli`, `docs/github-cache.md` and `docs/configuration.md`. Without the section nothing changes.
