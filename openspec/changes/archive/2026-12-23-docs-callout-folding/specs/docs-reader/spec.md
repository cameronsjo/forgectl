## ADDED Requirements

### Requirement: Foldable callouts
In a `vault` root, a callout whose marker is followed by `-` or `+` SHALL render as a collapsible block titled like the same callout without the sign, closed for `-` and open for `+`. A callout with no sign, and every callout in a `docs` root, MUST NOT be collapsible.

#### Scenario: Callout that starts closed
- **WHEN** a vault note contains `> [!tip]- More` with a body
- **THEN** the page shows the title `More` and the body stays hidden until the reader opens it

#### Scenario: Fold sign in a docs root
- **WHEN** a doc in a `docs` root contains `> [!NOTE]- More`
- **THEN** the callout is not collapsible
