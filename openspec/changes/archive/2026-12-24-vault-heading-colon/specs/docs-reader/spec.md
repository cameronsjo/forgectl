## ADDED Requirements

### Requirement: Colons in vault heading links
In a `vault` root, a heading link SHALL reach a heading that differs from it only by a colon where the other has a space. A heading that matches without this rule MUST win, and a `docs` root MUST NOT apply it.

#### Scenario: Link as Obsidian writes it
- **WHEN** a vault note links `[[Note#Step 1 Install]]` and `Note` has the heading `## Step 1: Install`
- **THEN** the link opens that heading and `docs check` reports no `broken_anchor` for it

#### Scenario: Exact heading also present
- **WHEN** a note has the headings `## a: b` and then `## a b`, and a link names `#a b`
- **THEN** the link opens `## a b`
