## 1. Renderer

- [x] 1.1 Cut each `desk ui` line to the window with `…` instead of a silent `MaxWidth` clip
- [x] 1.2 Wrap a script's sha256 in equal chunks in the details pane
- [x] 1.3 Wrap the snooze and mark-done prompts between choices

## 2. Tests and docs

- [x] 2.1 Tests at 66 and 120 columns: full hash across lines, four snooze choices, long title ends in `…`; each with a staged break
- [x] 2.2 `docs/commands/desk.md` describes the cut marker and the wraps
- [x] 2.3 A details pane cut at the bottom ends its last shown line in `…`; render tests for the header cut and a short window
