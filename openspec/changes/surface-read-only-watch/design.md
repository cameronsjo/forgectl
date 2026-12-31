## Context

A read-only worker reads text from outside the repository and runs in the operator's own checkout, so nothing contains a write it makes. The control has to be what it can do, not what it is told.

## Decisions

- **Take the tools away.** `--tools Read,Grep,Glob` and `--strict-mcp-config`. Measured on Claude Code 2.1.357 against a stub API that asked for each tool, with user settings that allow all of them: `--tools` alone refused `Write` and `Bash`, and an allowed user-scope MCP tool still wrote a file. With both flags nothing was written in print mode. An interactive session still connected to an open editor's MCP server, which offers `executeCode`, when IDE auto-connect was on. A `mcp__*` deny rule removes those tools and every other MCP tool, and `CLAUDE_CODE_AUTO_CONNECT_IDE=false` stops the connection. ADR-0010 declined `--strict-mcp-config` for ordinary workers because it drops the operator's servers; here that is the point.
- **No shell, not a shell allowlist.** The operator's own allow rules load too, and would add to any list forgectl passed.
- **No `WebFetch` or `WebSearch`.** The worker can read any file in the repository, and a URL or a query is a way to send one out. The cost is that something else has to hand the worker the text it watches.
- **claude only.** Codex's read-only sandbox does not cover its MCP servers, and pi has no posture flag. Either can be added when forgectl has a way to hold it to reading.
- **`[launch.worker] tools` narrows.** The worker gets the overlap of the two lists. An empty overlap is refused, since a worker with no tool can do nothing.
- **A mode cap of `default` as well.** The tools are the control. The cap keeps the modes that approve edits off a session that should make none.
- **A ledger flag, not an empty path.** Close finds a worktree by the worker's name. A row that says `read_only` lets it skip git, so a worktree of the same name that belongs to someone else is never touched.
- **Resume refuses, it does not reapply.** `forgectl resume` builds its flags from the launch profile, so a resumed watcher would have every tool in the same checkout, with the outside text already in its transcript. Refusing needs one check, where reapplying would need a second copy of the read-only build. `resume restart` skips the session before it signals, since its relaunch would be refused after the stop.
- **The session id is recorded outside the ledger row.** Close removes the row, and the transcript outlives it. The launch writes one empty file per session beside the ledgers before the worker starts, and nothing removes it. A record that cannot be read refuses the resume.

## Limits

- The operator's hooks run, and a hook can write.
- Reading is not confined to the repository by the tools. In `default` mode Claude Code asks before it reads elsewhere, unless the operator's rules allow it.
- Only `forgectl resume` refuses the session. `claude --resume` or `--continue`, run directly or through `forgectl launch`, brings back every tool. A `/clear` in the worker starts a session with an id forgectl did not record.
- With an enterprise `managed-mcp.json`, Claude Code 2.1.357 refuses `--strict-mcp-config` and exits, so the worker does not start.
- From inside a linked worktree, the repository root is the main checkout, so the worker reads the branch checked out there.
