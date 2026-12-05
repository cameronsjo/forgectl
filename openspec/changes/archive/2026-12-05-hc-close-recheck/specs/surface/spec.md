## ADDED Requirements

### Requirement: hc close re-checks identity
Under hc, `surface close` MUST check the terminal's address, creation time and `forgectl.surface` label with `hc get` immediately before `hc kill` and again immediately before `hc rm`. When the check after `hc kill` finds the address empty or holding another terminal, close MUST NOT run `hc rm` and SHALL report the worker closed.

#### Scenario: Address reused while kill runs
- **WHEN** the worker's terminal is removed during `hc kill` and another terminal takes its address
- **THEN** `surface close` reports the worker closed and does not run `hc rm` on the newcomer
