## Why

The operator reads asks in Astrolabe, an app outside the terminal, but can only answer them in `desk ui` or `desk serve`. The app could call `desk respond`, but that records origin `agent` and tells the asking agent the answer did not come through an operator front end, so a real answer reads as unconfirmed. The operator asked to move the desk into the app, and answering an ask in its row is the first step.

## What Changes

- New flag `desk respond --via app`: the response is recorded with `via` `app` and origin `operator`, and the notify line names the app.
- It is refused with exit 4 in every environment `desk run` refuses (ADR-0016), before the ask is read and before any ssh call. The `--json` refusal is the existing `refused` object with `refused_keys`.
- `--via` takes no other value. A plain `desk respond` is unchanged and still records `agent`.
- With `FORGECTL_DESK_ASKS_HOST` set the check runs here, and `--via=app` travels to the host.

## Capabilities

### Modified Capabilities

- `desk`: an operator answer from an app.

## Impact

- `internal/desk/ask`: `ViaApp`, `OriginOf`, the notify wording. `internal/cli`: the flag, and `desk run`'s refusal shared with it.
- JSON: `response.via` can be `app` (additive). The asks host needs this version too; an older one exits 2 and records nothing.
- Related: CAM-2361, cameronsjo/forgectl#1391.
