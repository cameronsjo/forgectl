## Why

Every session pays for each word forgectl puts into it. A one-word `surface send` message cost 97 tokens, 96 of them wrapper, and mail used its own `[forgectl-msg]` markers while briefs already used the envelope that mirrors hc's. The operator asked for shorter texts, wrapped like herdr-core's.

## What Changes

- `surface send` mail and forgectl's own notices arrive in forgectl's envelope: `<forgectl from="<sender>" kind="mail" reply="…">`. The `to` name and the message id leave the text; the ledger keeps both.
- Every mail still says that it is not from the operator and approves nothing. forgectl cannot tell whether a recipient still has an earlier message in its context, so this line is not moved to a once-per-session text.
- The launch preamble, the worker rules, the read-only rule, the provenance note and the report instruction are shorter. Every rule stays. The approve-and-merge rule no longer names `forgectl-msg` blocks, because mail is tagged text now.

## Impact

- `internal/surface/mail/envelope.go`, `internal/surface/worker/brief.go`, `internal/surface/worker/envelope.go`.
- Readers: the resume picker drops the previous preambles too (`worker.LaunchPreambles`). Cadence's structured-prompting contract, `herdr-bridge` and the timeline script already know `<forgectl …>`.
- A body that writes the old markers still has them rewritten.
- Docs: `docs/herdr.md`.
- Issue: none; asked for by the operator on 2026-12-27.
