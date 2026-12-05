## Why

`surface close --surface hc` checks the terminal's identity with `hc get`, then runs `hc kill` and `hc rm` on its address. hc hands addresses out again, so a terminal removed and replaced while close runs could take the worker's address, and the next call would reach it (#1449). hc has no expected-identity guard on `kill` or `rm`, so the check has to sit as close to each call as forgectl can put it.

## What Changes

- The `hc get` identity check (address, creation time, `forgectl.surface` label) stays the last hc call before `hc kill`.
- After `hc kill`, close reads the terminal again before `hc rm`. When the address is empty, or holds a terminal whose creation time or label is not the worker's, the worker's own terminal is already gone: close reports it closed and does not run `hc rm`.
- The window between `hc get` and `hc kill` stays open until hc adds a guard; the code records it as debt.

## Impact

- `internal/surface/hcadapter/close.go` and its tests.
- Issue: #1449.
