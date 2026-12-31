## Why

A claude worker runs in a pane nobody watches. In `acceptEdits`, every shell command off the allow lists stops at a prompt and waits for the operator, so an unattended queue spends most of its time in `needs-you`. The best-practices setup series (cameronsjo/cadence-ecosystem `docs/plans/2026-12-18-best-practices-setup-series.md`, Task 1b) moves every session, workers included, to `auto`. A worker loads the operator's allow rules, and in `auto` an allow rule skips the classifier, so the flip alone would leave `Bash(git:*)`, `Bash(bash:*)` and similar commands unchecked. Claude Code's `autoMode.classifyAllShell` closes that: in `auto` it drops every Bash allow rule and sends each shell command to the classifier.

## What Changes

- The built-in claude worker permission mode is `auto` (was `acceptEdits`). The cap stays `auto`; `[launch.worker] permission_mode = "acceptEdits"` restores the old behavior.
- Every claude worker's `--settings` carries `autoMode.classifyAllShell: true`, so the guarantee travels with the worker and does not depend on the machine's user settings. Measured on Claude Code 2.1.352: `--settings` honors the key.
- `--inherit-mode` still never raises a worker; a claim of `auto` cannot lift an explicit `acceptEdits`.

## Impact

- `internal/launch/posture.go` (`workerDefaultPermissionMode`), `internal/launch/invocation.go` (`workerClaudeSettings`, `workerClaudeEditSettings`, the forgectl#1060 comment) and their tests.
- Docs: `docs/adr/0010-worker-auto-permission-mode.md` (2026-12-18 amendment), `docs/herdr.md`, `docs/commands/launch.md`, the `launch init` template, the `LaunchWorker` doc comment.
- Failure mode: a classifier refusal goes back to the worker; after 3 in a row or 20 in a session, Claude Code shows a prompt and the worker waits as `needs-you`. The coordinator no longer sees commands the classifier approves.
- The open `worker-github-app` change modifies the same surface requirement; its delta now says `auto` by default too, so archiving it later does not revert this.
