## 1. Warning

- [x] 1.1 Test: a redirect on a command warns; the presence check, a non-TTY script and a commented line do not; the queued bytes and sha256 are unchanged.
- [x] 1.2 Find stdin redirects from `/dev/tty` in a TTY item's script and add one warning per line to `desk add`.
- [x] 1.3 Document it in `docs/commands/desk.md`, the `desk add` help and the skill's desk reference.
