## 1. Detection

- [x] 1.1 `resume.InCodeMode`: last `repl-mode` record for the session id in its transcript, with tests.

## 2. Resume

- [x] 2.1 Set `CLAUDE_CODE_EXPERIMENTAL_CODE_MODE=1` in the exec env for a Code Mode session, last in the merge, with a stderr note.
- [x] 2.2 Print it on an `env` line under `--dry-run`.
- [x] 2.3 Test exec env and dry-run for a Code Mode, a left-Code-Mode, an ordinary and a transcript-less session.

## 3. Docs

- [x] 3.1 `docs/commands/resume.md` and the command's long help.
