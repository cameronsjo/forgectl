## ADDED Requirements

### Requirement: Desk ui marks every cut
`forgectl desk ui` MUST NOT clip a line silently: a line too wide for the window SHALL end in `…`. A script's sha256 SHALL wrap onto further lines and MUST never be cut silently; a details pane too short for its lines SHALL end its last shown line in `…`. The snooze and mark-done prompts SHALL wrap their choices onto further lines so every choice stays on screen.

#### Scenario: Full hash at 66 columns
- **WHEN** `desk ui` shows a script's details in a window 66 columns wide
- **THEN** all 64 hex characters of its sha256 appear across consecutive lines, none followed by `…`

#### Scenario: Snooze prompt at 66 columns
- **WHEN** the operator presses `s` on an open ask in a window 66 columns wide
- **THEN** the prompt lists `1 one hour`, `2 four hours`, `3 until 9:00 tomorrow` and `4 one week`, wrapping onto a second line

#### Scenario: Long ask title
- **WHEN** an ask's title is wider than the list column
- **THEN** its row ends the title in `…`

#### Scenario: Details pane too short for the hash
- **WHEN** `desk ui` shows a script's details in a window 66 columns wide and so few rows that only the hash's first line fits
- **THEN** that line ends in `…`
