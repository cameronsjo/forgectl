## Why

`surface close --surface hc` checks the terminal's identity with `hc get`, then runs `hc kill` and `hc rm` on its address. hc hands addresses out again, so a terminal removed and replaced while close runs could take the worker's address, and the next call would reach it (#1449). hc has no expected-identity guard on `kill` or `rm`, so the check has to sit as close to each call as forgectl can put it.

## What Changes

- The `hc get` identity check (address, creation time, `forgectl.surface` label) stays the last hc call before `hc kill`.
- After `hc kill`, close reads the terminal again before `hc rm`. When the address is empty, or holds a terminal whose creation time is not the worker's, the worker's own terminal is already gone: close reports it closed and does not run `hc rm`. When the same terminal (address and creation time) carries another label, it is still the worker's: close refuses, does not run `hc rm`, and keeps the ledger row.
- The windows between the last `hc get` and `hc kill`, and between the last `hc get` and `hc rm`, stay open (one hc round trip each) until hc adds an expected-identity guard; the code records them as debt (#1579).

## Impact

- `internal/surface/hcadapter/close.go` and its tests, `surface close` help, `docs/herdr.md`.
- Issue: #1449.
