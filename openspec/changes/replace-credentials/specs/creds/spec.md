## ADDED Requirements

### Requirement: Values never leave the writer
No `creds` verb SHALL accept a value as an argument, or print, log or return one. `creds replace` MUST take a value from a no-echo prompt, piped stdin or `--clipboard`, or make it, and MUST hand it only to the SOPS writer. `creds list` and `creds show` MUST NOT decrypt anything.

#### Scenario: A value typed in the name's place
- **WHEN** the operator runs `forgectl creds replace <a secret>`
- **THEN** the command fails, and the error does not repeat the argument

#### Scenario: A replacement runs
- **WHEN** `creds replace` runs any command
- **THEN** no argument of that command holds the old or the new value

### Requirement: List every name
`creds list` SHALL print every slot of every store the catalogue names, with its group, the day it last changed, its expiry and what reads it. A slot with no catalogue line MUST be listed as unsorted. `--json` MUST emit the same facts.

#### Scenario: A mass re-encryption
- **WHEN** one commit was the last to change twelve or more slots
- **THEN** their date is marked "or earlier"

#### Scenario: No catalogue
- **WHEN** the repository has no `credential-catalog.yaml`
- **THEN** the command exits 2 and says how to name another repository

### Requirement: Refuse what one step can't do
`creds replace` MUST refuse a credential that is locked, on hold, unsorted, or needs a change in more than one place, before it reads any input. It MUST also refuse a name that more than one slot has. The catalogue on `origin/main` SHALL decide.

#### Scenario: A locked credential
- **WHEN** the operator runs `creds replace` on a name marked `who: locked`
- **THEN** the command refuses and nothing changes

### Requirement: Nothing leaves the machine before the yes
`creds replace` MUST test a pasted value at its service first, where the repository has a test, and MUST stop when the service refuses it or gives no clear answer. It MUST then ask once. Off a terminal, or with `--json`, it MUST refuse unless `--pr-only`, `--yes` or `--dry-run` says how far to go. With `--yes` or `--json`, or with either end off a terminal, it MUST NOT open a prompt for the value.

#### Scenario: The provider refuses a pasted value
- **WHEN** the verify script exits 3 for the new value
- **THEN** no branch is pushed and the command says nothing has changed

#### Scenario: An agent runs it with no flag
- **WHEN** `creds replace <name>` runs without a terminal
- **THEN** it exits 2 before reading stdin

### Requirement: Only the slot changes
Before it pushes, `creds replace` MUST compare the encrypted file with the one on `main` and MUST stop unless the only differences are the slot, now one encrypted value, and SOPS' own MAC and date.

#### Scenario: The edit touches a second slot
- **WHEN** another slot's line differs after the edit
- **THEN** the command names the line number and pushes nothing

### Requirement: Merge only what was pushed
`creds replace` MUST merge only at the commit it pushed, and only when GitHub allows the merge and no required check has failed. It MUST NOT deploy a pull request that was merged at another commit. When the file changed on `main` meanwhile, it MUST close its pull request and write the same value again on top of the new `main`.

#### Scenario: Another credential merges first
- **WHEN** GitHub reports a conflict
- **THEN** both changes are on `main` at the end, and the operator is asked once

#### Scenario: A required check fails
- **WHEN** a required check fails
- **THEN** the command names it, leaves the pull request open and merges nothing

### Requirement: Test after the deploy
After the deploy, `creds replace` MUST test the new value and then the old one, and report both. When the service refuses the new value, it MUST put the old one back through the same checks, unless the file has changed since. An error MUST say how far the change got. Until the old value is deployed again, it MUST report the refused one as live.

#### Scenario: The service refuses the new value
- **WHEN** the verify script still exits 3 for the new value after two minutes
- **THEN** the old encrypted file is on `main` and deployed again, and the command exits non-zero

#### Scenario: The old value still works
- **WHEN** the new value is accepted and the old one is too
- **THEN** the command says so, and where to revoke it when the catalogue knows
