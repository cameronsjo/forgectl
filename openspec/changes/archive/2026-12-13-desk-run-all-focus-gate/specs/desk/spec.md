## ADDED Requirements

### Requirement: Run all refuses where y would
`a` MUST NOT open its prompt, and `y` in that prompt MUST NOT run, while `y` would refuse any item `a` would run because the window is too small to show that item's short sha256, WHAT and WHY, measured with the cursor on that item. It SHALL say so in one line instead, and the footer MUST NOT offer `a` while this holds.

#### Scenario: Window too short for the focus panel
- **WHEN** two waiting items' full hashes fit under the `a` prompt but the window is too short to show the selected item's short sha256, WHAT and WHY
- **THEN** `y` and `a` both refuse, `a` opens no prompt, and the footer does not offer `a`

#### Scenario: Window shrinks while the prompt is open
- **WHEN** `a` opened its prompt in a tall window and the window then shrinks until `y` would refuse one of its waiting items
- **THEN** `y` in the prompt runs nothing, closes it, and says why in one line
