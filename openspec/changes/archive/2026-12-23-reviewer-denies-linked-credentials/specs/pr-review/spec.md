## ADDED Requirements

### Requirement: Credential denies follow symlinks
When a credential store the Claude reviewer is denied is a symlink, sits under one, or holds one at any depth, the real file or folder it led to at launch MUST be denied too, to the reviewer's tools and to its commands. A link that leads nowhere readable, to a device, or to the system's public CA bundle SHALL be ignored. A folder the caller can neither list nor search SHALL be skipped with a warning.

#### Scenario: Linked file inside a store
- **WHEN** `~/.kube/config` is a link to a file in a dotfiles folder
- **THEN** the reviewer can read neither path, and can still read the rest of that folder

#### Scenario: Linked store
- **WHEN** `~/.aws` is a link to a folder elsewhere
- **THEN** the reviewer can read nothing in that folder

### Requirement: Undeniable credential links refuse the review
A Claude review MUST be refused with an error naming the path when a link's target cannot be denied, or is or holds a path the review uses: its own directories, or a PR review's gh config and CA bundles. It MUST also be refused when the stores hold more than 200,000 entries or link to more than 1,000 targets. A dry run MUST report the same refusals, except for the review's own directories.

#### Scenario: Too many links
- **WHEN** `~/.password-store` holds 3,000 links to separate files elsewhere
- **THEN** the review is refused before dispatch

#### Scenario: Store linked to a folder holding the review
- **WHEN** `~/.aws` is a link to a folder that holds the review's workspace
- **THEN** the review is refused before dispatch, and the error names the folder
