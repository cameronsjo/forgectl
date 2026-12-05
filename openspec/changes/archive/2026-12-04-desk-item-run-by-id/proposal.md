## Why

A native Run control in another app (Linear CAM-2361) needs three things from the desk that only the terminal dashboard has today: the whole item as data, a way to run one item by name, and the run's result where the agent that staged the item can read it. Today `forgectl desk` runs an item only from the dashboard (`y` and `a`), and `desk serve` deliberately never runs one.

Tracking: Linear CAM-2360. No `cameronsjo/forgectl` issue exists yet; the plan hands that up (design.md, question Q4).

## What Changes

- **Item as JSON.** `desk status NAME --json` gains additive fields: `script` (with `--script`), `script_sha256`, `script_utf8`, `script_hidden_runes`, `hash_matches`, `staged` (`folder`, `session`, `terminal`, `terminal_core`, `pane`), `output`, `output_cut`, `output_utf8`, and `item.run_by`. No field is renamed or removed (ADR-0008).
- **Where it was staged.** `desk add` records the folder it ran in and the Claude Code session id, when set. Both are reported by the stager, not provenance.
- **Run by name.** New verb `desk run NAME --sha SHA256 [--json] [--deadline S]`. It makes the same `Claim` call the dashboard's `y` makes, with the full hash the caller showed a person, starts the same supervisor, follows the run, and prints the outcome, the script's exit code and its output. A wrong hash and changed bytes are told apart by a new `ErrWrongSHA`; a TTY item is refused before the claim and stays waiting.
- **Not from an agent, and not from a desk item.** `desk run` refuses with exit 4, before anything else, when its environment carries any agent-session or terminal-pane variable (the set every hc call scrubs) or `FORGECTL_DESK_ITEM`, a new marker every item, batch step and TTY run gets. A person at a terminal keeps using `y`; the verb is for an app that draws its own press-to-run control.
- **Who ran it.** A claim records `run_by` (`dashboard` or `cli`) in the item's meta.
- **Result back to the staging session.** Through files the desk already writes, read with `desk watch NAME` and `desk status NAME --json`, which now carries `output`. The script's output now arrives inline on a read the skill prescribes, so the skill gains a data-not-instructions rule for it.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `desk`: item detail as data, `desk run`, staging facts, the desk-item marker, `run_by`.

## Impact

- New verb: `desk run` (`--sha`, `--json`, `--deadline`). New exit uses: 4 for an agent or desk-item caller, 75 for a passed deadline. New `--json` failure code `refused`.
- New `desk status` flag `--script` and new fields; new meta keys `folder`, `session`, `run_by`; new item environment variable `FORGECTL_DESK_ITEM`.
- `docs/commands/desk.md`, `docs/exit-codes.md`, `docs/json-contract.md`, the README desk rows, the bundled skill's `references/desk.md`, a new ADR (0016) for running from a non-terminal caller, and a cross-reference in ADR-0012.
- No change to the dashboard's keys, `desk serve` (still never runs), `desk ui`, the asks log, or any approval surface outside forgectl.
