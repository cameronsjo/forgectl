# The `--json` stderr contract

Exit statuses follow one table: [exit-codes.md](exit-codes.md).

[ADR-0008](adr/0008-agent-contract.md) rule 2 puts `--json` on every verb that reports state, and says what goes to stdout. This page covers the other stream: what a `--json` verb writes to stderr when it exits non-zero ([#862](https://github.com/cameronsjo/forgectl/issues/862)).

Under `--json`, forgectl never writes its human error frame (the styled `ERROR` block) to stderr. A non-zero exit takes one of two forms:

- **The verdict is already on stdout.** A verb that reports a problem as its result puts the full JSON verdict on stdout and exits with its documented code. It writes no error object to stderr, because the verdict already says what went wrong. Examples: `doctor` finding a failed check, `docs check` with error findings, `preflight` finding a misaligned project, `pr repair` finding unsettled sessions, `update` with a failed step, `projects list --strict` on a partial inventory, `status --strict` with a section that is not `ok`, `launch stats` with skipped rows (the `skipped_rows` field), `surface ready` reporting a worker that is blocked, gone, unreadable, core-not-running, or not ready, `surface brief` with an outcome other than `sent`, `surface wait` with a state other than `settled`, `surface read --report` with `found: false`, `surface close` with `closed: false`, `pr dash` when both of its gh queries failed, and `desk run` with an `outcome` other than `finished` at rc 0 (`finished` with another rc, `lost`, `skipped`, `wrong_sha`, `changed`, `not_runnable`, `not_waiting` or `not_found` at exit 1, `running` at exit 75; see [commands/desk.md](commands/desk.md)), and `desk watch NAME` the same way with `finished`, `lost`, `skipped`, `not_found` or `running`.
- **The verb failed before it emitted anything.** stdout stays empty, and stderr gets exactly one JSON object, on one line. A verb whose failure has notes behind it (`review`, `pr prs` and `projects list` when every query failed, or `projects list` with an unknown `--host`) puts them in the object's `error` text instead of printing them as lines before it.

A verdict can gain fields without changing its `state` or exit code. `surface ready`, `surface wait`, `surface list` and `surface watch` add `finished: true` and `exit_code` (`surface watch` also adds `removed` once the terminal leaves hc) for an hc worker whose program exited cleanly (exit 0 or 130, no signal); `state` stays `gone` and the exit code stays 1, so callers that test `state == "gone"` or the exit status keep working. The fields are absent for every other ending.

`--json` never changes an exit code. The same failure exits with the same code with or without it.

Some failures happen before any verb starts: a `config.toml` that does not parse or cannot be read (exit 2), and an environment forgectl cannot resolve its directories from, such as an unset `$HOME` or a relative `$XDG_CONFIG_HOME` (exit 2). These follow the same rule. When the verb you ran declares `--json` and you passed it, stderr gets that verb's one failure object in place of the plain `forgectl: …` line: code `failed` for most verbs, and the family shapes below for `env check` and the docs verbs. `launch` declares no `--json`, because everything after `launch` goes to the harness, so a `launch` failure stays a plain line.

Some verbs also write documented progress or notes to stderr under `--json`: the `update` transcript, `herdr organize`'s human report, `projects list`'s and `review`'s per-host degradation notes on a run that still produced rows, `pr prs`'s and `pr dash`'s per-query notes, and `sessions why`'s match count. Those lines are part of the verb's normal output. The contract only rules out the human error frame on top of them.

## The failure object

Most verbs use this shape:

```json
{"error": "<message>", "code": "<code>", "path": "<file>"}
```

All three keys are always present.

| `code` | When |
| --- | --- |
| `usage_error` | Nothing was attempted, and the call can fix it. Either forgectl rejected a flag or positional argument before the verb ran (an unknown flag, a flag missing its value, a wrong number of arguments), or the verb refused the call itself, before doing any work, and exited 2: `review` with a malformed `--repo` or an unknown `--kind`, a `surface` verb with a worker name the ledger does not hold. |
| `not_configured` | Something the verb needs is not set up: a required setting is unset, or a program it runs is not on `PATH`. Fix the setup; retrying the same call cannot help. The exit status is the one the verb already used: 2 when it checks its setup first (a `sessions` verb with no concordance DSN, a `surface` verb with no `hc`, `sweep` with an unset `[sweep]` key), 1 when it finds out midway (`review` or `pr prs` with no `gh`). |
| `unavailable` | A service the verb depends on is set up but did not answer: the sessions database, GitHub, or the hc core a worker runs on. Retry later, then report it. The exit status is 1. |
| `failed` | The verb ran and failed before it wrote its verdict, for example because a subprocess failed (exit 1, or a legacy 2 such as `surface list` when `git worktree list` fails). Also a setup failure raised before any verb started, such as a `config.toml` that does not parse (exit 2). |
| `refused` | A safety rule said no, and the same call will not pass (exit 4). Today `desk run` from an agent session, a terminal pane or a desk item. The object adds one key, `refused_keys`: the matched environment variable names, sorted, never their values ([ADR-0016](adr/0016-desk-run-from-a-non-terminal-caller.md)). |
| `unknown_command` | The verb or subverb named does not exist (`forgectl zzbogus --json`, `forgectl desk zzbogus --json`), so nothing ran. It exits as the same call does without `--json`: 2 (1 under `k8s`). A caller can read it as "this forgectl has no such verb" rather than a bad call. |

A service that answered and said no is `failed`, not `unavailable`: a rejected password, a `gh` that is not signed in, a rate limit. So is a failure forgectl cannot tell apart: `ssh` exits 255 both when the desk host is down and when it refuses the login. When several GitHub queries fail for different reasons, or a second source fails too, the code is `failed` and the `error` text names each cause (`sweep` names only the first). `projects list` reports `failed` when no source answered, because its local folder failed as well.

`not_configured` and `unavailable` were added after `usage_error` and `failed` shipped, and took some failures over from them. [exit-codes.md](exit-codes.md#json-code-strings-that-changed) lists every one. Treat a `code` you do not know as detail and branch on the exit status.

`path` is the one resolved file the failure is about, relative to the repository root, when there is one. Today only env-file refusals set it. Everywhere else it is `""`.

A flag error is reported as JSON even when `--json` comes after the bad flag (`--bogus --json`), because forgectl stopped parsing at `--bogus` and never reached `--json`. That scan skips a token that is the value of a flag it knows takes one, including after a bundled shorthand group such as `-vH`, where the last letter takes the next token when it names a flag that takes a value. In `projects list --host --json --bogus`, `--json` is the value of `--host`, so the error comes out as the human message. Once flags have parsed, `--json` counts only if it parsed as the `--json` flag. In `projects list --host --json a b`, `--json` is the value of `--host`, so the argument error comes out as the human message.

## Verbs with their own codes

Two verb families shipped their own shapes before this contract existed. Callers already parse them, so they are unchanged (ADR-0008: JSON shapes change only additively).

- **`env check`** uses the same `{"error","code","path"}` object with its own codes: `file_not_found` (exit 2) and `check_failed` (exit 1, used for usage errors too). See [commands/env.md](commands/env.md).
- **The `docs` verbs** (`list`, `check`, `search`) write `{"error","code","root"}`, where `code` is the integer exit code, not a string, and `root` names the docs root a failure stopped on. One case differs from the rule above: a partial `docs search` writes its full response to stdout **and** a code-1 object to stderr. If stdout fails partway through a `docs search` response, the part already written stays on stdout, truncated, next to a code-1 object on stderr whose `error` names the write failure rather than roots that could not be searched. `docs list` behaves the same way when stdout fails: part of its JSON array may already be on stdout, truncated, and stderr gets one code-1 object naming the write failure. See [commands/docs.md](commands/docs.md#exit-codes-and-errors).

## Enforcement

`newRoot` installs the contract on every command that declares `--json` (`installJSONErrorContract` in `internal/cli/json_errors.go`), so a new verb inherits it without extra wiring. A verb that writes a verdict and then exits non-zero calls `jsonVerdict` to exit silently.

`TestJSONStderr_BadFlag_EveryVerb` walks the whole command tree and sends each `--json` verb through fang with a bad flag. `TestJSONStderr_NoUnwrappedErrorSites` fails when a `--json` verb uses a cobra hook or check the contract cannot wrap: a required flag, a flag group, a `PreRun`, `PostRun`, `PersistentPreRun` or `PersistentPostRun` hook, or a parent command with no argument validator.
