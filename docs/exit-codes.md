# Exit codes

One table for every forgectl verb ([ADR-0015](adr/0015-exit-code-table.md), [#1085](https://github.com/cameronsjo/forgectl/issues/1085)). Branch on the exit status first. The JSON `code` string on stderr is detail, and several strings share one exit status.

| Code | Class | Meaning | Default action |
| ---: | --- | --- | --- |
| 0 | `ok` | The verb did what its name says. Includes "already done", and an empty list or search. | Continue. |
| 1 | `failed` | The verb ran and the result did not hold: a failed step, drift, a partial result, a refusal that carries its reason, a degraded `--strict` report. The default for an error with no class. | Read the output. Re-run once if it names a transient cause; otherwise stop and report. |
| 2 | `usage` | Nothing was attempted, and the caller or operator can fix it: a bad flag or argument, an unknown verb, a malformed name, something absent or unconfigured (no terminal, no herdr pane, no backend on `PATH`), a config that does not parse. | Stop. Fix the call or setup. Do not retry it unchanged. |
| 3 | `unauthorized` | A credential is missing, rejected, or may not do this. | Stop. Escalate to whoever owns the credential. |
| 4 | `refused` | A safety rule said no, and the same inputs will not pass. Today `surface send` between two workers while `peer_messages` is off, and `desk run` from an agent session, a terminal pane or a desk item ([ADR-0016](adr/0016-desk-run-from-a-non-terminal-caller.md); code `refused`, with `refused_keys`). | Stop. Escalate. |
| 5 | `unreachable` | Reserved. No verb emits it. | |
| 6 | `not_found` | Reserved. No verb emits it. | |

5 and 6 are reserved for a later phase, which is built only when a caller needs to tell "not found" or "unreachable" apart from "failed". A new verb must not use them for anything else.

## Outside the table

- **75** (`slot run` found no free slot within `--wait` and did not run the command; `desk watch` reached `--deadline`, and the last line holds the resume command; `desk run` reached its deadline while the run goes on, and the verdict's `resume` holds the `desk watch` command; `surface send` queued a message it could not deliver yet, and a later `send`, `flush` or hook event retries it), **130** (interrupted) and **141** (stdout closed); `desk run` uses both only after the run has started, and the run goes on. `resume` also uses 130 for a cancelled pick.
- **Pass-through verbs** return a child's code: `launch`, `surface _exec`, `docs read` (the reader's status), `k8s` (kubectl's, including a remote command's), `desk watch` for its run's rc, and `slot run` (the command's). Their help says so. 126, 127 and 128 and above are never assigned for forgectl's own errors, apart from 130 and 141.

## Where usage keeps exit 1

A verb whose 2 already means something else keeps usage errors at 1, so a 2 never means two things in one verb.

| Verb | Usage stays at | Why |
| --- | --- | --- |
| `env check` | 1 (`check_failed`) | 2 is "file absent", part of its documented contract. |
| `resume snapshot` | 1 | Wired as a Claude Code `Stop` hook. A `Stop` hook that exits 2 blocks the session from stopping, so `resume snapshot` never exits 2: not on a bad flag, an unresolvable `$HOME`, or a config that does not parse. |
| `surface event` | 1 | Wired as a Claude Code `Stop`, `UserPromptSubmit`, `StopFailure` and `Notification` hook. Exit 2 blocks the stop or erases the prompt, so `surface event` never exits 2, on the same terms as `resume snapshot`. |
| `k8s` | kubectl's code, else 1 | Pass-through. |

Setup failures raised before any verb starts (an unresolvable `$HOME`, a relative `$XDG_CONFIG_HOME`) follow the same exceptions, read from the command line. A config that does not parse exits 2 for every verb, `env check` included (unchanged from the previous release). `resume snapshot` never exits 2 when the command line names it exactly; a mistyped verb (`resume snapshott`) is an unknown flag on the `resume` group and exits 2, so the Stop hook must spell it exactly.

`docs` keeps every code it has (2 is its "could not run", timeout included). `resume` keeps 1 for "no session matched" and "ambiguous filter", and 2 for a running target. Existing setup 2s in `preflight`, `doctor` and `update` stay as they are.

## What changed from the previous release

| Path | Old | New |
| --- | ---: | ---: |
| Cobra flag error on every leaf outside the exceptions and `docs *` | 1 | 2 |
| Cobra argument-count error (`desk add`, `surface close`, `workflow run`, `env get`, `y file`, `proxy use`, `version x`, and the rest) | 1 | 2 |
| Unknown verb or subverb (`forgectl zzbogus`, `desk zzbogus`), and the `docs` group's own flag error | 1 | 2 |
| `config zzbogus`, `completion nonesuch` | 0 | 2 |
| Unresolvable `$HOME` or relative `$XDG_CONFIG_HOME` (not `resume snapshot`, which exits 0, and not `env check`, which stays at 1) | 1 | 2 |
| `resume` flag and argument errors (not `resume snapshot`) | 1 | 2 |
| `sessions sync`, `search`, `why`, `last` with no concordance DSN configured (`not_configured` under `--json`; `sync --dry-run` needs no DSN; a DSN that cannot be reached stays 1) | 1 | 2 |
| `review` with a malformed `--repo` or an unknown `--kind` (`usage_error` under `--json`) | 1 | 2 |
| `review` and `projects list` with a negative `--limit`, an unknown `--fields` name, or `--fields` without `--json`; `menu` with an unknown group (`usage_error` under `--json`) | 1 | 2 |
| `status` with a negative `--limit`, a `--timeout` of zero or less, `--limit` with `--tui`, or `--tui` with `--json` or `--strict` (`usage_error` under `--json`) | 1 | 2 |
| `pr prs` when every gh query failed (no list; under `--json` one failure object) | 0 | 1 |
| `pr dash` when both gh queries failed (the dashboard is still written) | 0 | 1 |

`desk show a/b --json` now reports `code: "usage_error"` instead of `failed`. Its exit status is unchanged by the code string (2). Since forgectl#1150 the same holds for every verb that refuses a call or its setup with exit 2, except missing setup (next section).

A script that tests `$? -eq 1` for "bad call" breaks. A script that tests non-zero is unaffected.

## JSON `code` strings that changed

`not_configured` and `unavailable` ([#1150](https://github.com/cameronsjo/forgectl/issues/1150)) take these failures over from `usage_error` and `failed`. No exit status changed. A caller that matches the old string on one of these rows must match the new one.

| Failure under `--json` | Exit | Old `code` | New `code` |
| --- | ---: | --- | --- |
| `sessions sync`, `search`, `why`, `last`: no concordance DSN configured | 2 | `usage_error` | `not_configured` |
| `surface list`, `status`, `read`, `ready`, `wait`, `brief`, `keys`, `close`, `forget`, `usage`: `hc` or `git` is not on `PATH` | 2 | `usage_error` | `not_configured` |
| `sweep`: a `[sweep]` key is unset, and no other key or flag is bad | 2 | `usage_error` | `not_configured` |
| `review`, `pr prs`, `sweep`, `surface status`: `gh` is not on `PATH` | 1 | `failed` | `not_configured` |
| `branch` with no `git`, `resume outdated` with no `claude`, `upgrade` with no `brew`, and any other verb that fails because a program it runs is not on `PATH` | as before | `failed` or `usage_error` | `not_configured` |
| `desk ask`, `asks`, `respond`, `withdraw` and `watch` on a remote desk: no local `ssh` (exit 1), or no `forgectl` on the host (exit 127) | 1, 127 | `failed` | `not_configured` |
| `sessions sync`, `search`, `why`, `last`: the database did not answer the connect (the host did not resolve, the connection was refused, dropped or timed out, or the server is starting or full). A connection lost during a later query stays `failed` | 1 | `failed` | `unavailable` |
| `review`, `pr prs`, `sweep`, `surface status`: GitHub was unreachable or timed out, for every query that failed | 1 | `failed` | `unavailable` |
| `surface read`: the hc core the worker runs on is not running | 1 | `failed` | `unavailable` |

`env check` and the `docs` verbs keep their own codes.
