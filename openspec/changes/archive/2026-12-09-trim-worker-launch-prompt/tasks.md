## 1. Audit

- [x] 1.1 Run the prompt audit on `internal/surface/worker/brief.go` against Claude Opus 5.5; report in `audit.md`.

## 2. Prompt

- [x] 2.1 Rewrite `WorkerRules` as one list, one item per control; split out `MarkerRule`.
- [x] 2.2 Tighten `ApproveMergeRule`, `CommandRules` (with its reason), `LaunchPreamble`, the report instruction and `ProvenanceNote`.
- [x] 2.3 Keep the resume picker stripping the previous preamble (`LaunchPreambles`).

## 3. Tests and docs

- [x] 3.1 Pin each control by its load-bearing words in `TestWorkerRulesClauses`; update the preamble, compose, provenance and CLI pins.
- [x] 3.2 Make the typed-cap "write fewer" case independent of the room's remainder.
- [x] 3.3 Update `docs/herdr.md` § The worker rule.
- [x] 3.4 Archive this change in the PR that merges it.

## 4. Split with the chief-of-staff brief

- [x] 4.1 List the rules the launch block and the chief-of-staff worker-brief template both carry, and give each one home (`design.md`).
- [x] 4.2 Trim the launch block where the split moves a rule out of it: none moves, so its text is unchanged.
