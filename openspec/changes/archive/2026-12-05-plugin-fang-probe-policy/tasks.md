## 1. Shared probe policy

- [x] 1.1 Move the policy and the probe-free run to `internal/fangsafe`, with `Execute` taking the error handler once.
- [x] 1.2 Bind `internal/cli` to it without changing forgectl's behavior.

## 2. Plugin binaries

- [x] 2.1 Route `forgectl-tmux`, `forgectl-herdr` and `forgectl-docs` through `fangsafe.Execute` with `fangsafe.PluginOptions` and their `[theme]` mode.
- [x] 2.2 Test that the tmux frames and exit codes match on both paths, including a silent coded error.
- [x] 2.3 Check live on a pty with `TERM=dumb` that `forgectl-tmux` writes no query before its refusal.
