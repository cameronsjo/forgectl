#!/usr/bin/env bash
# probe-hc-restart.sh: what survives when an hc core dies, on a throwaway core.
# Usage: scripts/probe-hc-restart.sh [--self-test]
# Never touches the live core: clears every HC_* handle, runs under its own
# HC_SESSION and XDG dirs, and refuses if the scratch core's pid is the live one.
set -uo pipefail

main() {
  local live_pid self_test=0
  [[ "${1:-}" == "--self-test" ]] && self_test=1
  live_pid=$(hc server status --json 2>/dev/null | jq -r '.pid // empty')
  unset HC_SOCKET HC_TERMINAL_ID HC_TERMINAL_SOCKET HC_SCOPE HC_SESSION
  root=$(mktemp -d /tmp/hrp.XXXX) || exit 2
  mkdir -p "$root/state" "$root/config" "$root/w1" "$root/w2" "$root/w3" "$root/w4"
  export XDG_STATE_HOME="$root/state" XDG_CONFIG_HOME="$root/config" HC_SESSION="hrp-${root##*.}"
  echo "probe root: $root  session: $HC_SESSION  live core pid: ${live_pid:-none}"
  guard || exit 3
  (( self_test )) && { live_pid=$(core_pid); guard && { echo "SELF-TEST FAILED: guard let the live pid through"; exit 4; }; echo "self-test ok: guard refuses"; stop_all; exit 0; }

  hc run --bg --keep --cwd "$root/w1" --label probe.kind=kept-shell -- zsh -f >/dev/null
  command -v pi >/dev/null && hc run --bg --keep --cwd "$root/w2" --label probe.kind=kept-pi -- pi >/dev/null
  local k; k=$(hc run --bg --keep --json --cwd "$root/w3" --label probe.kind=killed --label restore.session=probe-123 -- zsh -f | jq -r .address)
  sleep 1; hc kill "$k" >/dev/null
  hc run --cwd "$root/w4" --label probe.kind=exited -- true >/dev/null
  sleep 4; snap before

  local p; p=$(core_pid); kill -9 "$p"; wait_gone "$p"; hc server status --json >/dev/null; sleep 5; snap after-kill9
  hc server stop >/dev/null; hc server start >/dev/null; sleep 5; snap after-stop-start
  p=$(core_pid); kill -TERM "$p"; wait_gone "$p"; hc server start >/dev/null; sleep 5; snap after-sigterm
  stop_all
  echo "results: $root/*.json"
}

guard() {
  local p; p=$(core_pid)
  [[ -n "$p" && "$p" != "$live_pid" ]] || { echo "REFUSE: scratch core pid '$p' is empty or the live core's"; return 1; }
}
core_pid() { hc server status --json 2>/dev/null | jq -r '.pid // empty'; }
wait_gone() { for _ in $(seq 1 50); do kill -0 "$1" 2>/dev/null || return 0; sleep 0.2; done; echo "core $1 did not exit"; }

snap() {
  local f="$root/$1.json"
  { hc server status --json | jq -c '{core: .core.id, pid}'; hc ls --all --json; } > "$f.raw"
  jq -s -c --arg step "$1" '.[0] as $c | {step: $step, core: $c.core,
    rows: [.[1].terminals[] | {address, state, reason}]}' "$f.raw" > "$f"
  local a; for a in $(jq -r '.terminals[].address' <(sed -n 2p "$f.raw")); do
    hc get "$a" --json | jq -c '{address, state, reason, kind: .labels["probe.kind"],
      session: .labels["restore.session"], argv: (.argv|join(" ")|.[0:80]),
      fg: ((.foreground.argv // [])|join(" ")|.[0:80]), cwd}'
  done > "$f.detail"
  echo "== $1 (core $(jq -r .core <<<"$(head -1 "$f.raw")"))"; cat "$f.detail"
}

stop_all() {
  local pids; pids=$(hc ls --all --json 2>/dev/null | jq -r '.terminals[].address' | xargs -I{} hc get {} --json 2>/dev/null | jq -r '.pid // empty')
  hc server stop >/dev/null 2>&1
  local q; for q in $pids; do kill -0 "$q" 2>/dev/null && kill "$q"; done
  return 0
}

main "$@"
