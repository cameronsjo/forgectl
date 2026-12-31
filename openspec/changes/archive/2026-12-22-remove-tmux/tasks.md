## 1. Remove tmux

- [x] 1.1 Delete the `forgectl-tmux` plugin, the tmux client, the session jumper and the session picker
- [x] 1.2 Refuse `--surface tmux` as an unknown name that names `hc`; keep saved tmux references decoding
- [x] 1.3 Print the chosen folder from `projects pick`, with the picker and candidates on stderr
- [x] 1.4 List reviews an older forgectl started as `?`, count them in no slot, and refuse to change or remove them
- [x] 1.5 Move the review lifecycle tests to an in-memory host
- [x] 1.6 Remove the tmux count from the hub and `menu --json`, and the `doctor` check
- [x] 1.7 Remove the tmux steps and job from CI and `scripts/check.sh`
- [x] 1.8 Keep the tmux pane variables in the strip, scrub and desk refusal, and the probe and passthrough handling
- [x] 1.9 Update `docs/`, the README Usage roster, the bundled skill, ADR-0002, ADR-0005 and ADR-0008
