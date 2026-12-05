## Why

The worker text envelope names its sender in `from`. When forgectl did not know the launching terminal (a plain shell, cron, tmux, any terminal outside hc and herdr), it wrote the constant `forgectl` there, the same name mail notices use. Two unrelated launchers outside hc and herdr then looked like one: a `surface brief` aimed at the wrong job arrived as `<forgectl from="forgectl" kind="brief">` and matched the worker's launcher. That is an ordinary mix-up, not an attack (#1469).

## What Changes

- When the launching terminal is unknown, or its id is unusable, the envelope has no `from` attribute: `<forgectl kind="launch|brief">…</forgectl>`. forgectl never writes a stand-in sender.
- The name `forgectl` stays reserved for mail notices: a terminal id that spells it, in any case, is skipped like any unusable id, so no launch or brief envelope carries it.

## Impact

- `internal/surface/worker/envelope.go`, `docs/herdr.md`.
- Receivers: cadence's structured-prompting contract takes a launcher from the launch envelope's `from` and already treats `forgectl` as no launcher; a missing `from` gives no launcher either.
- Out of scope: the low-priority crafted-input gaps in the body neutralizer noted on #1469.
- Issues: #1469.
