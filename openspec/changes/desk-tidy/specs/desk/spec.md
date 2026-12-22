## ADDED Requirements

### Requirement: Name the pull requests that make an ask moot
`desk ask` SHALL accept `--until-merged OWNER/REPO#NUMBER`, at most 5 times, and store the references on the ask as `until_merged`. A reference of any other shape MUST be a usage error, and nothing SHALL be recorded.

#### Scenario: Bad reference
- **WHEN** `desk ask --title x --until-merged https://github.com/acme/widget/pull/1` runs
- **THEN** it exits 2 and no ask is recorded

### Requirement: Withdraw asks whose work has merged
`desk tidy` SHALL withdraw each open or snoozed ask that names pull requests once every one of them has merged, with a reason naming them and `via` `tidy`. It MUST NOT record an answer or notify anyone. It MUST leave an ask alone when any of its pull requests is open, was closed without merging, or could not be read, and it SHALL exit 1 when one could not be read.

#### Scenario: Merged
- **WHEN** an ask names one pull request, it has merged, and `desk tidy` runs
- **THEN** the ask is `withdrawn` with the reason `merged: OWNER/REPO#N`, and a watcher on it exits 79

#### Scenario: One of two merged
- **WHEN** an ask names two pull requests and one is still open
- **THEN** the ask stays open

#### Scenario: Answered first
- **WHEN** the operator answers an ask before `desk tidy` withdraws it
- **THEN** the answer stands
