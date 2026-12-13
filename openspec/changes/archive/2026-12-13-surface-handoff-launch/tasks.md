## 1. Launch

- [x] 1.1 Add `Handoff` to `launch.InvocationRequest`: a non-worker build may take a prompt; a request may not be both.
- [x] 1.2 Route `surface launch --brief` without `--worktree` to a handoff that reuses the plain interactive launch with the prompt.
- [x] 1.3 Require `@<file>`, `--surface hc` and `--name`; apply `--parent` and `--herdr-space` to the hc adapter.
- [x] 1.4 Print the brief's path on stderr whenever a handoff does not launch.
- [x] 1.5 Add `handoff: {brief}` to the preview and the JSON result.

## 2. Tests and docs

- [x] 2.1 Tests for the preview, the real launch reaching `hc run --bg`, the refusals, the trust check, and the verbatim prompt; break each to see it fail.
- [x] 2.2 `docs/herdr.md` § Handoff launches, `README.md`, `surface launch --help`.
- [x] 2.3 Archive this change in the PR that merges it.
