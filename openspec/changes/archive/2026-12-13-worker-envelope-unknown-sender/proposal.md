## Why

When forgectl does not know the terminal that launched it (a plain shell, cron, tmux), the worker envelope named its sender `forgectl`, the same constant every time. Two unrelated orchestrators then looked like one launcher to a worker, and the launch preamble tells a worker that later text "from the same sender" is its fix-round channel. `forgectl` is also the reserved system sender of mail notices, so the envelope reused a name that means forgectl itself, not a launching terminal (CAM-1027).

## What Changes

- With no known launching terminal, the worker envelope carries no `from` attribute at all: `<forgectl kind="launch|brief">…</forgectl>`. There is no fallback name.
- A terminal id that fails validation (wrong shape, over 32 characters, or `forgectl` in any case) is never written into `from`; `Sender` skips it and tries the next source, and `Envelope` leaves the attribute out for any such value it is handed.
- A known terminal (`HC_TERMINAL_ID`, else `HERDR_PANE_ID`) is named exactly as before.
- Mail's system sender (`mail.SystemSender`, `forgectl`) is unchanged.

## Impact

- `internal/surface/worker/envelope.go`: `DefaultSender` removed; `Sender` returns `""` when no terminal is known; `Envelope` writes `from` only for a valid sender.
- Readers of the envelope: `internal/resume/index.go` (`workerTask`) cuts the opening tag by its `<forgectl ` prefix, so a tag without `from` is handled unchanged; a test now pins it. The typed-brief cap is still measured at the longest sender name, so its room is unchanged.
- Docs: `docs/herdr.md` (The envelope), `internal/skill/skill/SKILL.md`.
- Issue: CAM-1027.
