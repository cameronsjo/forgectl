# Desk script output: readable and colored

A desk item is read by a person who scans. Raw tool output (`systemctl show` dumps, bare `iptables` rules, a lone `rc=0`) tells them nothing about where they are, what passed, or what to do next. Every desk script, however short-lived, uses the prelude and rules below.

The prelude is inlined, never sourced: the desk hash covers only the item's own bytes (see "What the desk guarantees" in `desk.md`).

## Prelude

Paste this block at the top of the script, unchanged. It is bash 3.2-safe.

```bash
# --- desk prelude: readable output (bash 3.2-safe; inline it, never source it) ---
_c() { [ -z "${NO_COLOR:-}" ] || return 1; [ -n "${DESK_COLOR:-}" ] && return 0; [ "${TERM:-dumb}" != dumb ] && [ -t "$1" ]; }
if _c 1; then B=$'\033[1m' C=$'\033[36m' G=$'\033[32m' Y=$'\033[33m' R=$'\033[31m' D=$'\033[2m' X=$'\033[0m'; else B='' C='' G='' Y='' R='' D='' X=''; fi
if _c 2; then EY=$Y ER=$R EX=$X; else EY='' ER='' EX=''; fi
case "${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in *UTF-8*|*utf-8*|*utf8*|*UTF8*) OK='✓' NO='✗' BAR='━━' DOT='·' VB='│';; *) OK='+' NO='x' BAR='==' DOT='-' VB='|';; esac
_u()      { printf 'usage: %s\n' "$1" >&2; return 2; }
# a misused helper returns 2; where set -e would then end the run, it ends with a verdict instead
_m()      { local live; _u "$1" || :; case $- in *e*) live=1;; *) live='';; esac
  local off="$(set -e; false; echo off)" # its own statement: set -e is ignored inside || and if
  if [ -n "$live" ] && [ -z "$off" ] && [ "$BASH_SUBSHELL" = 0 ]; then verdict FAIL "stopped early: ${1%% *} was called with too few arguments"; fi; return 2; }
step()    { [ $# -ge 3 ] || { _m 'step N TOTAL "title"'; return; }; printf '\n%s%s Step %s of %s %s %s%s\n' "$B$C" "$BAR" "$1" "$2" "$DOT" "$3" "$X"; }
ok()      { printf '  %s%s ok%s    %s\n' "$G" "$OK" "$X" "$*"; }
info()    { printf '  %s%s %s%s\n' "$D" "$DOT" "$*" "$X"; }
warn()    { printf '  %s! WARN%s  %s\n' "$EY" "$EX" "$*" >&2; }
fail()    { printf '  %s%s FAIL%s  %s\n' "$ER" "$NO" "$EX" "$*" >&2; }
kv()      { [ $# -ge 1 ] || { _m 'kv KEY [VALUE]'; return; }; printf '  %-22s %s\n' "$1" "${2:-}"; }
quote()   { [ $# -ge 1 ] || { _m 'quote CMD [ARG...]'; return; }; local out rc; out="$("$@" 2>&1)" && rc=0 || rc=$?
  [ -n "$out" ] && printf '%s\n' "$out" | LC_ALL=C awk '{sub(/\r+$/,""); gsub(/\r/,"\n"); print}' | LC_ALL=C tr -d '\000-\010\013-\037\177' | sed "s/^/      $VB /"; return $rc; }
verdict() { # verdict PASS|FAIL "one line" (any case): prints the last line, then exits 0 or 1
  case "${1:-}" in [Pp][Aa][Ss][Ss]) printf '\n%sPASS%s  %s\n' "$B$G" "$X" "${2:-}"; exit 0;; [Ff][Aa][Ii][Ll]) ;; *) _u 'verdict PASS|FAIL "one line"' || :;; esac
  printf '\n%sFAIL%s  %s\n' "$B$R" "$X" "${2:-}"; exit 1; }
die()     { fail "${1:-failed}"; verdict FAIL "${2:-${1:-failed}}"; }
# --- end prelude ---
```

- **A word carries every status** (`ok`, `WARN`, `FAIL`, `PASS`); glyph and color are extras. Every glyph (`✓ ✗ ━ · │`) falls back to ASCII when the locale is not UTF-8.
- Color is on when the stream is a TTY, `NO_COLOR` is unset and `TERM` is not `dumb`; stdout and stderr are checked separately. `NO_COLOR` always wins. `DESK_COLOR=1` forces color where output is piped but a person still reads it, such as a remote step whose output is captured: `ssh host "DESK_COLOR=1 bash /tmp/x.sh"` (`ssh -t` gives the remote a TTY already).
- `quote` indents in normal color, not dim: faint text can vanish in some terminals. It keeps the command's exit code, and prints the evidence even under `set -e`. A failing `quote` then ends the script with no verdict line, so write `quote cmd || die "what failed"`. It drops control characters other than tab and newline, so a quoted escape sequence (an OSC 52 clipboard write, a title change) prints as inert text. Carriage returns that end a line are dropped; any other one starts a new line, so a progress bar that redraws with `\r` prints one line per redraw instead of one joined line. That suits short output; for a long-running command with a progress bar, quote a summary instead, such as its last lines through `tail -n 5`.
- `verdict` takes `PASS` or `FAIL` in any case; anything else prints a usage line and exits 1.
- `step`, `kv` or `quote` called with too few arguments prints a usage line to stderr and returns 2 instead of tripping `set -u`. Where `set -e` would then end the run with no verdict, it ends with `FAIL  stopped early: ...` and exit 1 instead. A call whose failure is handled (`||`, `if`), or one in a subshell or pipeline, only returns 2.
- `verdict` always exits (0 for PASS, 1 for FAIL), so there is exactly one verdict line. `die` is `fail` plus `verdict FAIL`.

## Rules

1. **Open with what it changes and what it will ask for**: `Reads only` or `Rewrites the 443 rule on ms-a2`, then `asks for: sudo on ms-a2 once, a 1Password ssh approval`.
2. **Number the steps** with `step`. Every check ends in `ok`, `warn` or `fail` saying what it means, not what the tool printed.
3. **Translate, don't dump.** Pick fields from `systemctl show` into `kv`; summarize iptables or JSON in one sentence (`443 rule present -> 10.42.0.119`). Raw output goes through `quote`, and only when it is evidence. Never quote a step that handles a secret.
4. **Quiet transport noise**: `ssh -o LogLevel=ERROR` (drops `Connection ... closed.`), `curl -sS`, `kubectl ... -o name`.
5. **sudo once per host.** sudo caches per tty, and every `ssh -t` is a new tty. Do all of a host's sudo work in one `ssh -t` session whose first command is `sudo -v -p '[ms-a2] sudo to <reason>: '`. Copy the remote part over with `scp` and run it with `bash`: a `bash -s` heredoc leaves sudo no stdin. Inline the prelude in the remote part too.
6. **End with one `verdict`**; its exit code is the run's.
7. **A failure says the state now and the next action**: `nothing changed`, `rolled back to 01170e9`, `run X next`.
8. **Reading it back (Claude side).** A `--tty` run's `done/<name>.log` is recorded by `script(1)` and keeps ANSI codes. Read the verdict with the codes stripped:

   ```bash
   tail -n 5 LOG | perl -pe 's/\e\[[0-9;]*m//g'
   ```
