# forgectl events — what changed on the PRs your sessions watch, and with the workers they launched

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

```sh
forgectl events watch --session "$ID" "owner/repo#12"      # this session hears about #12
forgectl events unwatch --session "$ID"                  # stop watching everything
forgectl events poll --interval 90s                      # read watched PRs until interrupted
forgectl events feed --session "$ID" --since 40 --json   # {"events": [...], "last": N, "skipped": N}
forgectl events state "owner/repo#12" --json               # the last snapshot; exit 3 when there is none
```

`forgectl events` turns changes on watched pull requests into typed events, so a Claude Code session hears about them without polling. A session that launches workers with `surface launch --worktree` gets their transitions in the same feed. Unix and github.com only: `events poll` refuses to run when `[github].host` names another host.

## Who reads it

- **The c3 mod** reads its session's feed on a timer and, when a turn ends, submits the new events as one prompt. Nothing for the model to start or remember.
- **cadence-hooks' merge gate** reads `events state` before a `gh pr merge`: head, checks at head, review counts at head, CITL, allowed merge methods.

## Events

| Kind | When |
| --- | --- |
| `pr.pushed` | the head moved |
| `pr.checks` | the head's rollup is `SUCCESS`, `FAILURE` or `ERROR`, and it changed, the head moved, or this is the first read |
| `pr.review` | another cadence-review marker from your own login counts at the head (`crit`, `imp` summed) |
| `pr.ready` | draft to ready for review |
| `pr.citl` | the `CITL` label went on |
| `pr.merged`, `pr.closed` | the PR is done; it comes off every watch list |
| `worker.done` | a worker's final message ended with a new REPORT line, or its last paragraph started with one; or its program exited 0 or 130 while it was not waiting |
| `worker.blocked` | a worker stopped short: a permission or MCP dialog has waited about six seconds, an API error ended its turn, its program exited 0 or 130 while still waiting after either, or its program exited any other way |
| `worker.idle` | a worker's turn ended with no new REPORT line |

The first snapshot of a PR records nothing, unless it is already merged or closed, or its checks have already finished. Each PR event carries `seq`, `at`, `kind`, `repo`, `pr`, and where it applies `head`, `checks`, `crit` and `imp`. Nothing else: no title, body, comment or reviewer name, since a feed line reaches a model.

## Worker events

A worker event carries `seq`, `at`, `kind` and `worker`, the name the launch gave it. The format also allows `repo` and `pr` together, which forgectl does not write yet. It goes to one feed: that of the Claude session that ran `surface launch`, whose id (`CLAUDE_CODE_SESSION_ID`) the launch records. No poller or `events watch` is needed. The worker's own turn hook writes it ([turn events](../herdr.md#herdr-core-hc-workers)), and the launch wrapper writes the one for a program that ended.

- An event is a reason to look, not a result: read the worker's report and check it. A worker writes its own REPORT line.
- One report makes one `worker.done`. A later turn that repeats it reads as `worker.idle`.
- An event from a turn hook whose feed write failed is written by the worker's next hook event or its exit. In rare cases that repeats an event. The event for the program's own exit is best effort: nothing runs after it, so if its write fails or takes too long, the event is lost.
- A terminal someone closed (SIGHUP or SIGTERM), and a program that ends while idle when its latest turn was the one that reported, write nothing new. Neither does one killed together with its wrapper.
- Codex and pi workers do not report turns yet, so only their exits show.
- A launch from outside a Claude session, or from one with no session id or inbox socket, records no owner, and its worker writes no events. After `/clear` the session has a new id: workers launched before it still write to the old feed.
- An older forgectl that rewrites the same mail ledger drops the recorded owner, and those workers then write no events. Upgrade every forgectl on the machine.

## Files

`$XDG_STATE_HOME/forgectl/events/` (else `~/.local/state/forgectl/events/`), mode 0700:

| File | Holds |
| --- | --- |
| `watch.json` | session id to the PRs it watches (at most 50 each) |
| `state.json` | each PR's last snapshot, and the last seq |
| `log.jsonl` | every event |
| `feed.<session>.jsonl` | one session's events, its workers' included |
| `lock` | the flock writers take exclusive and readers shared |

A log or feed past 1 MiB is cut to its newest 500 lines. Snapshots no session watches are kept for 7 days.

## Running the poller

Run `forgectl events poll` in a terminal of its own, or under launchd. Each poll costs one GraphQL call per watched PR; `--interval` is at least 30s. `--once` polls once, for a cron line or a test.
