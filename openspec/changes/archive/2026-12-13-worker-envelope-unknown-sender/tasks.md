## 1. Envelope

- [x] 1.1 Drop `DefaultSender`; `Sender` returns no name when no terminal is known
- [x] 1.2 `Envelope` writes `from` only for a valid id that is not forgectl's reserved name
- [x] 1.3 Check every reader of the envelope's `from` (resume picker, tests, docs)

## 2. Tests and docs

- [x] 2.1 Tests: unknown terminal gives no `from`; a rejected id gives no `from`; a known terminal is unchanged; each with a staged break
- [x] 2.2 `docs/herdr.md` and the bundled skill describe the omitted attribute
