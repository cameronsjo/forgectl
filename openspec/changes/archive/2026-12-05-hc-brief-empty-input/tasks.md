## 1. Empty input after the Escape

- [x] 1.1 Test first: a scripted surface whose screen shows a draft after the Escape refuses at step `input`, naming the worker, with no paste and no record; a draft that clears within the wait sends; a dialog after the Escape refuses at once.
- [x] 1.2 `awaitEmptyInput` in `internal/cli/surface_hc.go`, called by `sendBriefHC` between the Escape and the record; the refusal holds `briefEscapeSpacing`.
- [x] 1.3 Wire the worker's name and `briefClearWait` through `hcBriefLocked` and `runSurfaceBrief`.

## 2. Docs

- [x] 2.1 `surface brief --help` and `docs/herdr.md` (Brief) describe the read and its refusal.

## 3. Finish

- [x] 3.1 `go test` for `internal/cli` and `internal/surface/...`, `gofmt`, `golangci-lint` v2.13.1.
- [x] 3.2 Archive this change in the PR that finishes it.
