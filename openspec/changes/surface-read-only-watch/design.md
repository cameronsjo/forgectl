## Context

A read-only worker reads text from outside the repository and runs in the operator's own checkout, so nothing contains a write it makes. The control has to be what it can do, not what it is told.

## Decisions

- **Take the tools away.** `--tools Read,Grep,Glob` and `--strict-mcp-config`. Measured on Claude Code 2.1.357 against a stub API that asked for each tool, with user settings that allow all of them: `--tools` alone refused `Write` and `Bash`, and an allowed user-scope MCP tool still wrote a file. With both flags nothing was written. ADR-0010 declined `--strict-mcp-config` for ordinary workers because it drops the operator's servers; here that is the point.
- **No shell, not a shell allowlist.** The operator's own allow rules load too, and would add to any list forgectl passed.
- **No `WebFetch` or `WebSearch`.** The worker can read any file in the repository, and a URL or a query is a way to send one out. The cost is that something else has to hand the worker the text it watches.
- **claude only.** Codex's read-only sandbox does not cover its MCP servers, and pi has no posture flag. Either can be added when forgectl has a way to hold it to reading.
- **`[launch.worker] tools` narrows.** The worker gets the overlap of the two lists. An empty overlap is refused, since a worker with no tool can do nothing.
- **A mode cap of `default` as well.** The tools are the control. The cap keeps the modes that approve edits off a session that should make none.
- **A ledger flag, not an empty path.** Close finds a worktree by the worker's name. A row that says `read_only` lets it skip git, so a worktree of the same name that belongs to someone else is never touched.

## Limits

- The operator's hooks run, and a hook can write.
- Reading is not confined to the repository by the tools. In `default` mode Claude Code asks before it reads elsewhere, unless the operator's rules allow it.
- Managed MCP configuration was not tested with `--strict-mcp-config`.
