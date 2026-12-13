## 1. Dashboard row

- [x] 1.1 Report a running TTY item as `working`, and a failed one as `blocked`, `<item>: exit <rc> · log <path>`, never `error`, with tests.
- [x] 1.2 Re-assert the row (clear when there is nothing to report) after each TTY item, with a test.
- [x] 1.3 Report the dashboard's own crash as `error`, `desk stopped unexpectedly`, with a test.
- [x] 1.4 Give `tui.DeskOptions` the `OnItemStart` and `OnItemEnd` hooks, with a test.

## 2. Nested forgectl

- [x] 2.1 Keep a forgectl inside a desk item from writing OSC 7501 on a root-record host, with a test.

## 3. Docs

- [x] 3.1 `docs/commands/desk.md` and `docs/commands/workflow.md`: the item reports, the crash report, the desk-item gate.
