## ADDED Requirements

### Requirement: Credential denies follow symlinks
When a credential store the Claude reviewer is denied is a symlink, sits under one, or holds one at any depth, the real file or folder it leads to MUST be denied too, to the reviewer's tools and to its commands. A link that leads nowhere readable or to a device SHALL be ignored. The review MUST be refused when a link's target cannot be denied, when it holds the workspace, the review's temp dir or a worktree's shared git directory, or when the stores hold more than 200,000 entries.

#### Scenario: Linked file inside a store
- **WHEN** `~/.kube/config` is a link to a file in a dotfiles folder
- **THEN** the reviewer can read neither path, and can still read the rest of that folder

#### Scenario: Linked store
- **WHEN** `~/.aws` is a link to a folder elsewhere
- **THEN** the reviewer can read nothing in that folder

#### Scenario: Store linked to a folder holding the review
- **WHEN** `~/.aws` is a link to a folder that holds the review's workspace
- **THEN** the review is refused before dispatch, and the error names the folder
