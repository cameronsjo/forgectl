## MODIFIED Requirements

### Requirement: Cockpit refresh limits
In the cockpit, only `git` SHALL refresh on its own, every 60 seconds, with no network call. `prs`, `clean` and `bench` MUST refresh only on `r` or `R`. The first `prs` read MAY reuse a saved GitHub result, and a `prs` refresh on `r` or `R` MUST ask GitHub. A section MUST refresh at most once every 15 seconds, run at most one refresh at a time, and refuse another refresh until a timed-out source has actually returned.

#### Scenario: Refresh pressed twice
- **WHEN** `r` is pressed on `prs` twice within 15 seconds
- **THEN** the second press is refused with a wait message and no second `gh` search runs

#### Scenario: Refresh after a saved result
- **WHEN** the cockpit opened on a saved `prs` result and `r` is pressed on `prs`
- **THEN** the section searches GitHub
