## Why

An agent that finished the work behind a desk ask had no way to close it. The only verb that closes an ask is `desk respond`, and agents must never answer asks: an answer means a person approved or did something, so an agent answering its own ask turns "the work is done" into "the operator approved". Linear CAM-2547.

## What Changes

- New verb `desk withdraw ASK-ID --reason TEXT [--from-other]`: a terminal ask state, `withdrawn`, that is not an answer.
- `withdrawn` is not a response kind: `desk respond`, `--allow` and the operator front ends cannot produce it.
- `desk ask` stores an asker token (a sha256 of `$CLAUDE_CODE_SESSION_ID`, never a flag). Withdraw must present the same token; a different session, a caller with no session id, or an ask with no stored token needs `--from-other`, which is recorded on the withdrawal. Refusal exits 4.
- With `FORGECTL_DESK_ASKS_HOST` set, the client sends the token as `FORGECTL_DESK_ASKER` and clears `CLAUDE_CODE_SESSION_ID` in the remote command, so the host stores and checks it.
- `desk watch --responses ASK-ID` prints the `withdrawn` line and exits 79, so a watcher fails closed.
- Withdrawn asks show with their reason in `desk asks --all`, `desk ui` and the `desk serve` history, notify nobody, and do not count against the open-ask limits.

## Capabilities

### Modified Capabilities

- `desk`: asks can be withdrawn by their asker.
- `agent-contract`: exit 79 joins the codes outside the table.

## Impact

- `internal/desk/ask`, `internal/cli/desk_ask*.go`, `internal/cli/desk_asks_remote*.go`, `internal/desk/deskweb`, `internal/tui/desk_asks.go`, `docs/commands/desk.md`, the bundled skill's desk reference.
- The remote ssh command gains two environment assignments. No new listener or outbound call.
