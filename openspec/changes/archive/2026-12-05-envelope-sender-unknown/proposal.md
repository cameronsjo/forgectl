## Why

The worker text envelope names its sender in `from`. When forgectl did not know the launching terminal (a plain shell, cron, tmux, any terminal outside hc and herdr), it wrote the constant `forgectl` there, the same name mail notices use. Two unrelated launchers outside hc and herdr then looked like one: a `surface brief` aimed at the wrong job arrived as `<forgectl from="forgectl" kind="brief">` and matched the worker's launcher. That is an ordinary mix-up, not an attack (#1469).

## What Changes

- When the launching terminal is unknown, or its id is unusable, the envelope has no `from` attribute: `<forgectl kind="launch|brief">…</forgectl>`. forgectl never writes a stand-in sender.
- Under tmux, screen or zellij, which copy the outer terminal's ids into every pane, the sender is unknown too; in a herdr pane `HERDR_PANE_ID` wins over an inherited `HC_TERMINAL_ID`, as host detection decides.
- A launch with no sender opens with a preamble that says so, instead of naming "the same sender" as the fix-round channel.
- The name `forgectl` stays reserved for mail notices: a terminal id that spells it, in any case, or starts with it before a separator, is skipped like any unusable id, so no launch or brief envelope carries it.

## Impact

- `internal/surface/worker/envelope.go`, `internal/surface/worker/brief.go`, `internal/resume/index.go`, `internal/skill/skill/SKILL.md`, `docs/herdr.md`.
- Receivers: cadence's structured-prompting contract (rows 9 and 10) requires `from=` and only excepts `forgectl`; a from-less envelope matches neither row, so a companion cadence change must make `from` optional before this ships.
- Out of scope: the low-priority crafted-input gaps in the body neutralizer noted on #1469.
- Issues: #1469.
