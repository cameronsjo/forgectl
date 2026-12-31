## MODIFIED Requirements

### Requirement: Approval acts only on what is on screen
The dashboard SHALL show the selected item's first 12 sha256 hex characters with its WHAT and WHY, and `y` MUST run nothing while the window is too small to show them. The dashboard MUST NOT offer a key that runs several items at once.

#### Scenario: Rescan changes the selection
- **WHEN** a rescan, not a keypress, puts a different waiting item under the cursor
- **THEN** the next `y` refuses once instead of running the new item

#### Scenario: No run-all key
- **WHEN** the operator presses `a` on the dashboard with several waiting items
- **THEN** nothing runs and the footer does not offer `a`

### Requirement: Record who started a run
A claim SHALL record `run_by` in the item's meta: `dashboard` for the dashboard's `y`, `cli` for `desk run`. `desk status NAME --json` SHALL show it as `item.run_by`, `""` for runs before the field existed.

#### Scenario: Run from the app
- **WHEN** an item was started with `desk run`
- **THEN** `desk status NAME --json` shows `item.run_by` `cli`

## REMOVED Requirements

### Requirement: Run all refuses where y would
**Reason**: The `a` key is gone (#1482); `y` advances the cursor, so each item is approved on its own with its focus panel on screen.
**Migration**: Press `y` on each waiting item.
