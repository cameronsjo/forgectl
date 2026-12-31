## Context

The three built-in harnesses each have an argv builder in Go. A declared harness has none, so config has to say how a profile maps to its flags.

## Decisions

**Declared, not a fourth built-in.** The issue offers a built-in `agy` adapter, declared harnesses, or both. Declared harnesses cover `agy` and every later CLI. A built-in adapter would pin another vendor's flags in forgectl without a binary here to measure them against.

**`permission_modes` is a table keyed by forgectl's own mode names**, not a `{value}` template. Each entry holds the arguments for one mode. The profile's `permission_mode` keeps one vocabulary, so the strictness table, `--no-danger`, and a `claude` launch or resume in the same directory still understand it. A template would pass `acceptEdits` to a CLI that spells it `accept-edits`.

**An unmapped mode refuses**, with or without a table, so a misspelled table cannot drop a mode. A CLI with no flag for a mode says so with an empty list, and `launch which` lists the field as not passed.

**Bypass is only a mode.** `allow_danger` is on by default and, for claude, only makes bypass reachable. Another CLI's flag may turn it on, so `allow_danger` never adds an argument to a declared harness. The two known bypass flags are refused anywhere but in `permission_modes.bypassPermissions`, which `--no-danger` refuses to use. Whatever the table declares for `bypassPermissions` is treated the same way, so another CLI's spelling is covered once it is declared.

**The whole table is gated on config file trust.** A binary path is already refused from a config file others can write. A declared harness chooses a program and its arguments (`bash -c …`), so the verdict covers the table even when `bin` is unset.

**No workers, no handoffs.** Both rest on a posture forgectl can rank and cap. forgectl cannot check what a declared harness does with a mode's arguments, so both refuse, as they do for any harness they do not know.

**Statistics record `custom`.** The row's harness is a closed vocabulary and a name could identify a private tool.

## Risks

- An older forgectl reading a row with `custom` counts it as skipped.
