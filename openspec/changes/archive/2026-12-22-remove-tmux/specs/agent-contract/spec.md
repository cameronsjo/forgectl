## MODIFIED Requirements

### Requirement: No interaction without a terminal
A verb MUST NOT open a picker, prompt, or confirmation unless stdin and stdout are both terminals. When a choice would be needed and no terminal is present, the verb SHALL print the candidate set to stdout, one per line, and exit non-zero without acting on any candidate. One exception: `projects pick`, whose stdout is a path, SHALL use stderr in place of stdout for its picker and candidates.

#### Scenario: Picker verb run from a pipe
- **WHEN** `forgectl pr pick` finds two open PRs and stdout is not a terminal
- **THEN** both candidates are written to stdout, one per line
- **AND** the command exits 1 with an error saying a selection is required, and no review is started
