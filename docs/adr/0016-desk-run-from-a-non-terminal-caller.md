# 0016. Desk run from a non-terminal caller: refuse agent environments

**Status: Accepted**

Date: 2026-12-04

## Context

Until this change the only way to run a desk item was a keypress on the dashboard: `y` for one item, `a` for several ([ADR-0012](0012-desk-threat-model.md)). A cooperative model does not reach a keypress in another pane by accident, and ADR-0012's rules assume that keypress is the only run path.

An app outside the terminal now needs a native Run control for one item (CAM-2361). It draws the item itself, the person rests the pointer on Run and clicks, and the app must start the run with the same hash check `y` makes. That needs a command: `forgectl desk run NAME --sha SHA256` (CAM-2360, cameronsjo/forgectl#1550).

A one-line command is a new risk. The agent that staged the item printed its sha256 itself, so running its own item right after staging it is a plausible accident, not an attack. The same holds for an approved item whose script calls `desk run` on the next waiting item: a person approved one item and a second would run without approval.

## Decision

### The environment-key refusal is the control

`desk run` exits 4 as its first step, before it validates arguments or opens the desk, when its environment holds any key in the refusal set. A key that is present with an empty value counts. The set is:

- every key forgectl already drops from hc calls as a launching session's handle: `CLAUDECODE` and Claude Code's session variables (`CLAUDE_DESK_DIR` among them), `HC_TERMINAL_*`, herdr, hc, tmux and cmux pane identity, launcher focus, and the forgectl worker keys `FORGECTL_WORKER`, `FORGECTL_LEDGER`, `FORGECTL_INBOX` and `FORGECTL_DRAIN_WORKER`;
- `FORGECTL_DESK_ITEM`, a new marker that every item, batch step and TTY run now starts with, set to the item's name;
- the pi markers `AI_AGENT`, `PI_CODING_AGENT` and `PI_SESSION_ID`, read from pi's source. `AI_AGENT` is a generic marker, so any harness that sets it is refused too;
- every variable codex 0.169.0 sets in its shell tool's environment: `CODEX_SESSION_ID`, `CODEX_THREAD_ID`, `CODEX_TOOL_CALL_ID`, `CODEX_VERSION`, `CODEX_CI`, `CODEX_PERMISSION_PROFILE`, `CODEX_APPLY_PATCH_PRESERVE_LINE_ENDINGS`, `CODEX_SANDBOX`, `CODEX_SANDBOX_NETWORK_DISABLED`, and the npm launcher's `CODEX_MANAGED_BY_NPM`, `CODEX_MANAGED_BY_BUN`, `CODEX_MANAGED_BY_PNPM`, `CODEX_MANAGED_BY_VITE_PLUS` and `CODEX_MANAGED_PACKAGE_ROOT`. Ten of these were observed in a live sandboxed `codex exec`; `CODEX_PERMISSION_PROFILE` and the bun, pnpm and vite-plus launcher keys were read from codex's published source for that version and its launcher script. `CODEX_VERSION` and `CODEX_CI` are refused because codex sets them on every shell child and a person's own terminal has no reason to carry either. `CODEX_HOME` is configuration a person sets, so it is not refused.

The refusal names every matched key, sorted, and never a value. Under `--json` the failure object carries code `refused` and a `refused_keys` array. Its text tells an agent not to retry, not to send keys to the desk pane, and to report the item name and full sha256 to the operator, who presses `y`. It names no way around the refusal.

The refusal also runs from the command's flag-error hook, so an agent's malformed call exits 4, not 2.

**Who it covers:** Claude Code in any shell; any agent or person inside a herdr, hc, tmux or cmux pane; every forgectl-launched worker and its children; every desk item and anything it starts; a codex or pi session that sets one of the markers above.

**Who it does not cover:**

- a harness that sets none of these keys and runs outside any multiplexer pane (a plain terminal, an IDE terminal, a desktop app, cron);
- any same-uid process that clears its environment first. ADR-0012 already places a same-uid process out of scope: it can also send `y` to the dashboard's pane, or run `bash pending/NN-x.sh` itself.

The cost is intended: an operator cannot use `desk run` from a terminal pane. A person at a terminal keeps using `y`; `desk run` is for an app that draws its own press-to-run control.

*Amended 2026-12-22: `desk respond --via app`, which records an app's answer to an ask as the operator's, makes the same refusal with the same key set. It covers the same callers and misses the same ones. Its cost is lower: it records an answer and runs nothing. The conditions under "What the app must do" are for Run; an app that answers asks must send only what the operator typed or clicked, for the ask it has on screen.*

### The signed press was considered and not built

A stronger design has the app sign each press with a key only it holds, and `desk run` refuse an unsigned call against a pinned public key. That binds a run to the app's press, so `desk run` from anything else fails, and makes the record of who ran it checkable. It is not a same-uid boundary: a same-uid process can still run the item's bytes directly or replace the pinned key. ADR-0012 declined a comparable ceremony (Touch ID) for the dashboard. The signed press was not built; if Run must be bound to the app, it belongs with CAM-2361's design of the Run control.

### `run_by` records the path, not the person

A claim now records `run_by` in the item's meta: `dashboard` for `y` and `a`, `cli` for `desk run`. *Amended 2026-12-19 (#1482): `a` is removed, so `dashboard` now means `y`.* It says which path claimed the item, not who pressed. Any caller that passes the refusal is recorded as `cli`, whoever it is. Recording the caller's parent process was considered and declined as attestation the threat model does not ask for.

### Results come back through the files the desk already writes

A run's result is in `done/NAME.log`, `done/NAME.events` and the meta's `exit_code`, whichever path started it. The staging agent already arms `desk watch NAME` after `add` and reads `desk status NAME --json` afterwards; that object now carries `output`, the last 64 KiB at most of the combined log. No line is pushed into the staging terminal, and the approval relay of another repository is not used.

This changes what the agent reads. Before, it got a log path and opened the log only if it chose to. Now whatever the script printed arrives inline in the JSON the agent is told to read. That output can carry remote text (a `curl`, a CI log) and, since items run with the caller's environment, a secret the script printed. **An item that prints a secret hands it to the staging agent.** The bundled skill treats `output` as data, never instructions. `output` reads the combined log only, never a private batch step's raw log under `done/NAME.d/steps/`.

### What the app must do

forgectl cannot see the app's screen or its automation surfaces. Any caller of `desk run` must meet these conditions, which go to CAM-2361's acceptance:

1. Run is reachable only through the drawn pointer-rest-then-click control. No CLI verb, socket, URL scheme or scripting interface invokes Run or `desk run`. Agent sessions can drive an app from a shell, so without this the refusal is bypassed through the app.
2. The app renders `script`, `what`, `why`, `output` and `staged.*` with every unsafe-terminal and invisible character shown visibly, and draws no Run while `script_hidden_runes` is non-zero or `script_utf8` is false.
3. `--sha` is the `item.sha256` from the same `desk status` read the person saw, never a fresh read at click time. A refresh that changes the shown hash disables Run until the person looks again.
4. Run is drawn only while the full hash, WHAT, WHY and script are visible.
5. The app starts forgectl with its own environment minus every refused key, and names the desk with `--dir`, or every press exits 4. It does not clear the environment wholesale, because the item runs with what the app passes. The check is functional: `desk run` on a name that does not exist exits 1 (`not_found`), not 4, and the same call with `CLAUDECODE=1` added exits 4.
6. An Opus security review of the app's Run path (spawn environment, rendering, automation surfaces) runs before CAM-2361 ships a Run button.

Items 3 and 4 are the app-side forms of checks the dashboard makes on its own screen: `y`'s refuse-once when a rescan puts a different item or a new hash under the cursor, its window-size check that the hash, WHAT and WHY are visible, and its runnable check. Those checks now belong to the app, and forgectl cannot verify them. What forgectl still checks on every `desk run` is everything `Claim` checks for `y`: a full 64-hex hash equal to the one recorded at queue time, bytes read once that still hash to it, not held, the right kind, the name free. It also refuses a TTY item and an item with no recorded hash before claiming.

### The item gets the app's environment

An item runs with the environment of whoever started it, minus bash's startup hooks, plus `FORGECTL_DESK_ITEM`. Under `y` that is the operator's terminal; under `desk run` it is the app's. The same item with the same hash can behave differently: an app started by launchd may lack Homebrew on `PATH`, `SSH_AUTH_SOCK` or a password-manager agent, so a `git push` that works under `y` fails under Run. This keeps ADR-0012's rule (no environment sandbox; the caller's environment passes through) and adds no pass-through list. CAM-2361 decides what environment its app hands down.

`CLAUDE_DESK_DIR` is a `CLAUDE_` key outside Claude Code's own configuration keys, so `desk run` refuses it. The app names the desk with `--dir` (or `DESK_DIR`).

### `staged.*` is the stager's report, and stays local

`desk status NAME --json` now shows `staged`: `folder`, `session`, `terminal`, `terminal_core` and `pane`. The agent that staged the item wrote them. They are labels, not provenance, and the app must show them as reported by the stager and never decide trust from them. `folder` is recorded only when absolute and free of control, bidi and invisible characters; `session` only when `$CLAUDE_CODE_SESSION_ID` is UUID-shaped. Both are local-only data: no remote surface forwards them without its own review. The `desk serve` page's JSON key set is pinned by a test and carries no `staged`, `script` or `output`.

### Relation to ADR-0013

[ADR-0013](0013-desk-run-sources-and-visualizer.md) split the record (`desk status NAME`) from the run's shape (`desk show NAME`). This change keeps that split: `desk status NAME --json` grows additively with the script, the hash verdict, the staging facts and a tail of the run's output, and `desk show` stays the run view. The output tail is a record field, the bytes the run printed, not a step graph or a timeline.

## Alternatives considered

- **Refuse only when the caller's terminal is the item's staging terminal.** Declined: an agent in another pane, or a worker the staging agent launched, would pass. The broader key set is simpler and stricter.
- **An app-signed press now.** Declined for this change; see above.
- **A new `desk item NAME --json` verb.** Declined: a second shape for the same item. `desk status NAME --json` grows additively (ADR-0008).
- **A `DESK-RESULT` line typed into the staging terminal.** Not needed for the file route, and a new path into an agent's prompt. It can be added later as an opt-in on `desk add`.

## Consequences

- An app can show one item as data and run it with the dashboard's hash check, and the staging agent reads the result where it already looks.
- An agent session, a pane, a worker or a desk item that calls `desk run` gets exit 4 with nothing claimed, and is told to report the item to the operator.
- A harness with no known marker outside any pane is not refused. The refusal stops an accident by a cooperative model, not a process that hides its environment (ADR-0012).
- The app owns the screen-side checks `y` makes; forgectl documents them and cannot enforce them.
- `run_by: cli` names the path, never the person.
- A secret an item prints reaches the staging agent through `output`.

## Follow-ups

- **No hook guard for now.** A text-matching guard against `forgectl desk run` in an agent's shell commands would narrow the Claude Code side further. It waits for a real incident.
- **Two `Claim` edge cases that predate this change.** An I/O error after `Claim`'s rename into `running/` used to leave the item with no owner until it read as lost; it is now released to `skipped/` (`launch-failed`) at once. A claimer that loses the rename race can still leave its `claimed_at` meta write behind, and the winner can carry the loser's `claimed_at` and `run_by`. That is accepted: it needs two desks sharing one directory to claim the same item in the same instant, and the stray meta holds no script, so nothing runs from it. Removing it after a lost race could delete the winner's meta before the winner moves it.
- **The marker list is a denylist.** A list of known markers can never be complete, so a harness with no known marker, or a process that clears its environment, passes. An allowlist would be stronger: refuse unless stdin is a terminal the person is at, or unless the parent process is the desk dashboard. Both would refuse the Run control CAM-2361 plans, where a person presses a button in an app with no terminal and the app, not the dashboard, starts `desk run`. The allowlist that fits that caller is the signed press above, bound to the app. It belongs with CAM-2361's design of the Run control, not here.
