## 1. Confirm the shipped behavior

- [x] 1.1 Check every worker verb's `--surface` default in `--help` and in code (`addWorkerSurfaceFlag`)
- [x] 1.2 Check `--surface herdr` exits 2 with the legacy-backend error

## 2. Spec, comments and test

- [x] 2.1 Correct the "hc worker verbs" requirement to the shipped default
- [x] 2.2 Correct the code comments that called herdr the default
- [x] 2.3 `TestWorkerVerbsDefaultToHc` pins the default for every verb and the herdr refusal, each with a staged break
