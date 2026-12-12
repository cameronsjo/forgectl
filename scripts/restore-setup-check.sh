#!/usr/bin/env bash
# restore-setup-check.sh: is this machine set up so a reboot or a closed herdr
# space can be undone? Read-only and idempotent: one line per check, exit 1 if
# any check fails. Runbook: docs/operations/restore-after-restart.md.
#
# Overrides (for tests): RESTORE_CHECK_PI_TREE (live pi-extensions checkout),
# RESTORE_CHECK_AGY_STATUSLINE (agy's status line script).
set -uo pipefail

PI_TREE="${RESTORE_CHECK_PI_TREE:-$HOME/Projects/pi-extensions}"
AGY_STATUSLINE="${RESTORE_CHECK_AGY_STATUSLINE:-$HOME/.dotfiles-core/gemini/antigravity-cli/statusline.sh}"
fails=0

ok()   { printf 'OK    %-16s %s\n' "$1" "$2"; }
bad()  { printf 'FAIL  %-16s %s\n' "$1" "$2"; fails=$((fails + 1)); }

check_forgectl() {
    local v help
    if ! command -v forgectl > /dev/null 2>&1; then bad forgectl "not on PATH"; return; fi
    v="$(forgectl --version 2>&1 | head -1)"
    # A forgectl without a subcommand still exits 0 on "<sub> --help" (cobra prints
    # the parent help), so read the parent's command list instead.
    help="$(forgectl resume --help 2>&1)"
    if [[ "$help" =~ [[:space:]]wire[[:space:]] && "$help" =~ [[:space:]]restore[[:space:]] ]]; then
        ok forgectl "$v (has resume wire and restore)"
    else
        bad forgectl "$v has no resume wire/restore: brew upgrade forgectl"
    fi
}

check_herdr_app() {
    local ls_out
    if ! command -v herdr-app > /dev/null 2>&1; then bad herdr-app "not on PATH"; return; fi
    if ! ls_out="$(herdr-app ls 2>&1)"; then bad herdr-app "herdr-app ls failed: is the app running? ($(printf '%s' "$ls_out" | head -1))"; return; fi
    if printf '%s' "$ls_out" | jq -e 'has("held")' > /dev/null 2>&1; then
        ok herdr-app "fork build with held close (herdr-app ls lists held)"
    else
        bad herdr-app "running build has no held close: install the fork build and restart herdr-app"
    fi
}

check_wire() {
    local out rc
    command -v forgectl > /dev/null 2>&1 || return 0
    out="$(forgectl resume wire --check 2>&1)"; rc=$?
    if (( rc == 0 )); then ok "claude+codex" "hooks wired"
    else bad "claude+codex" "$(printf '%s' "$out" | tr '\n' ' ') -> run: forgectl resume wire"; fi
}

check_pi() {
    local f="$PI_TREE/extensions/pi-memory/continuity"
    if [[ -f "$f/restore-mark.ts" ]] && grep -q 'registerRestoreMark(pi)' "$f/index.ts" 2>/dev/null; then
        ok pi "continuity registers the restore mark ($PI_TREE)"
    else
        bad pi "no restore mark in $f: pull pi-extensions main, then /reload in Pi"
    fi
}

check_agy() {
    if grep -q 'resume mark --harness agy' "$AGY_STATUSLINE" 2>/dev/null; then
        ok agy "status line marks ($AGY_STATUSLINE)"
    else
        bad agy "no mark in $AGY_STATUSLINE: chezmoi apply (syncs dotfiles-core)"
    fi
}

check_restore() {
    local out rc
    command -v forgectl > /dev/null 2>&1 || return 0
    out="$(forgectl resume restore --check 2>&1)"; rc=$?
    if (( rc == 0 )); then ok "restore --check" "every running harness session is labelled"
    else bad "restore --check" "$(printf '%s' "$out" | tr '\n' ' ')"; fi
}

main() {
    case "${1:-}" in -h|--help|help) sed -n '2,7p' "$0"; return 0 ;; esac
    check_forgectl
    check_herdr_app
    check_wire
    check_pi
    check_agy
    check_restore
    if (( fails > 0 )); then printf '\n%d check(s) failed.\n' "$fails"; return 1; fi
    printf '\nAll checks passed.\n'
}

main "$@"
