## 1. Idle workers take briefs

- [x] 1.1 Test and set `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false` for claude workers in `buildEnv`.
- [x] 1.2 `Adapter.WorkerPromptScreen`: the screen alone when the history is incomplete; `ready` and `brief` use it.

## 2. Worker verbs never start a core

- [x] 2.1 `ListeningSocket`, recorded as `hc_socket` when the launch finishes.
- [x] 2.2 `Adapter.ForWorker` checks for a listening core before any hc call; `ErrCoreNotRunning` and `ErrCoreElsewhere`.
- [x] 2.3 The worker verbs use it and report the reason; tests run each verb against a stopped core.

## 3. Docs

- [x] 3.1 `docs/herdr.md` and the verbs' help.
