## Why

CAM-812 reported that the worker verbs default to `--surface herdr` and look only in herdr's ledger, so a worker launched on hc reads as missing unless the caller repeats `--surface hc`. The surface spec still says so: its "hc worker verbs" requirement reads "`--surface herdr|hc`, defaulting to `herdr`". The shipped binary has not behaved that way since herdr, cmux and tmux moved to plugins (#1523): every worker verb's `--surface` defaults to `hc`, `--surface herdr` exits 2 with the legacy-backend error, and hc is the one surface whose ledger the verbs open. The spec is the stale part, not the code.

## What Changes

- The "hc worker verbs" requirement names the shipped default: `--surface` defaults to `hc`, the only worker surface, and any other value exits 2 (a new scenario names the herdr refusal). `forget` and `tag` are named with the other verbs; they already take the flag.
- No behavior change. The cross-surface lookup CAM-812 asked for has nothing to search: there is one worker surface, hence one ledger per repo and hc session.
- Stale code comments that called herdr the default are corrected, and a test pins the default and the refusal for every worker verb.

## Impact

- `openspec/specs/surface/spec.md`: one MODIFIED requirement.
- `internal/cli/surface_hc.go` and the worker verbs' option comments.
- `internal/cli/surface_hc_test.go`: `TestWorkerVerbsDefaultToHc`.
- Issue: CAM-812.
