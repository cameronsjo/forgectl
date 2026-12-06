## 1. Sender

- [x] 1.1 `worker.Sender` returns "" when neither `HC_TERMINAL_ID` nor `HERDR_PANE_ID` gives a usable id
- [x] 1.2 `worker.Envelope` leaves `from` out for an empty or rejected sender instead of writing a fallback name
- [x] 1.3 Reject the reserved mail sender name as a terminal id, in any case
- [x] 1.4 Tests: two plain-shell launches share no sender, a plain-shell brief carries none, and no envelope carries the mail sender
- [x] 1.5 Document the from-less envelope in `docs/herdr.md`
- [x] 1.6 Give no sender under tmux, screen or zellij, and prefer `HERDR_PANE_ID` in a herdr pane
- [x] 1.7 Open a sender-less launch with `LaunchPreambleNoSender`, and strip it in the resume picker
