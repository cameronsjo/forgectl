## MODIFIED Requirements

### Requirement: Operator signal on add
When an item is queued, `add` SHALL notify the operator inside a herdr pane (a notification plus the pane's blocked state) and on macOS (a desktop notification), each switchable off under `[desk]` `notify_herdr` and `notify_macos`. The macOS notification SHALL post through the first of these that posts it: `herdr-app`, when it is on PATH and its command list has `app.notify`; `terminal-notifier`, when it is on PATH; osascript. A signal that fails MUST be reported as a `warning: operator signal failed:` line and MUST NOT fail the add. A notification osascript posted because a sender before it failed MUST be reported the same way, naming the cause and that a click opens Script Editor.

#### Scenario: herdr notification fails
- **WHEN** `desk add` queues an item and the herdr notification call fails
- **THEN** the item is still queued and the exit code is 0
- **AND** stderr carries a `warning: operator signal failed:` line naming the setting that turns it off

#### Scenario: herdr-app posts
- **WHEN** `desk add` queues an item and `herdr-app do app.notify` replies `{"ok":true}`
- **THEN** no other macOS sender runs

#### Scenario: herdr-app is closed
- **WHEN** `desk add` queues an item, `herdr-app do app.notify` exits non-zero and `terminal-notifier` is on PATH
- **THEN** `terminal-notifier` posts the notification and there is no warning

#### Scenario: herdr-app does not have the command
- **WHEN** `desk add` queues an item and `herdr-app commands` does not list `app.notify`
- **THEN** the next sender posts the notification, as if herdr-app were not installed

#### Scenario: terminal-notifier is not allowed to notify
- **WHEN** `desk add` queues an item, herdr-app does not post it and `terminal-notifier` exits non-zero
- **THEN** osascript posts the notification, the exit code is 0, and stderr warns that a click opens Script Editor

## ADDED Requirements

### Requirement: Desk banner through herdr-app
A desk banner posted through herdr-app SHALL carry the item's banner group as its tag and, when `desk add` runs in a herdr-app terminal, that terminal's id. The title and body MUST reach herdr-app as JSON strings, whatever text they hold. When the item runs or is skipped, its banner MUST be removed through herdr-app, when it has `app.withdraw_notification`, and through `terminal-notifier`, when it is on PATH.

#### Scenario: Item text that is valid JSON
- **WHEN** an item's banner body is `42`
- **THEN** herdr-app receives the string `"42"`

#### Scenario: herdr-app opened after the item was queued
- **WHEN** `terminal-notifier` posted an item's banner and herdr-app is open when the item is skipped
- **THEN** the banner is still removed

#### Scenario: herdr-app hangs while items leave the queue
- **WHEN** one process skips three items, `terminal-notifier` posted their banners and herdr-app does not answer the first removal in time
- **THEN** all three banners are removed
- **AND** herdr-app is not asked for the second and third
