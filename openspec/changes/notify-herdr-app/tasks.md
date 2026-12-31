## 1. Sender

- [x] 1.1 `internal/notify`: herdr-app first, when its command list has `app.notify`; then `terminal-notifier`; then osascript
- [x] 1.2 An equal share of the deadline for each sender
- [x] 1.3 `Remove` asks herdr-app and `terminal-notifier`
- [x] 1.4 Tests with fake runners, and a real child process standing in for herdr-app

## 2. Callers

- [x] 2.1 `desk add` warns only when osascript posted after a failure

## 3. Not done here

- [ ] 3.1 `doctor` names herdr-app as the sender in use (`internal/doctor/doctor.go` is in #1621)
- [ ] 3.2 Describe the sender order in `docs/commands/desk.md` (in #1746, #1747 and #1795)
- [ ] 3.3 Live on a Mac, with a herdr-app that has `app.notify`: post, click, replace, withdraw, notifications off, app closed
- [ ] 3.4 Decide whether to drop osascript (#1626, item 3)
- [ ] 3.5 Archive `clickable-notifications`, then this change
