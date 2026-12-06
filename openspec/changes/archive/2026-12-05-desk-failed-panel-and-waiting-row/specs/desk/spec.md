## ADDED Requirements

### Requirement: Failed run in the focus panel
When the selected row is a failed run, the focus panel SHALL show, in place of a script preview, the last non-blank lines of the run's log, sanitized as the log view sanitizes them, and MUST leave out the runner's `EXIT=` line. A batch's failed step SHALL come first. With no log line to show, the panel SHALL fall back to its `l to view the log` hint.

#### Scenario: Failed script
- **WHEN** the cursor is on a failed script whose log ends `error: no 0.69.0 section` then `EXIT=1`
- **THEN** the focus panel shows `error: no 0.69.0 section` and not `EXIT=1`

#### Scenario: Failed batch
- **WHEN** the cursor is on a failed batch whose step `test` failed
- **THEN** the focus panel names `failed step test` above the log's last lines

### Requirement: Cut failed-run log
When the log tail the focus panel reads starts mid-line, that partial line MUST NOT be shown, unless it is the only line the tail holds besides the `EXIT=` line. Then the panel SHALL show that line's end, marked with a leading `…`.

#### Scenario: One line longer than the read
- **WHEN** a failed run's log ends in a single line longer than the tail the panel reads
- **THEN** the focus panel shows that line's end after a leading `…`, not only the hint

### Requirement: Dashboard waiting row
While items wait for approval, the dashboard SHALL report `blocked` with `kind=permission` and `<N> waiting` over OSC 7501. On a host that takes id'd records the row goes out under the record id `forgectl-desk`, a sibling of the `forgectl` id other commands use; on a host that takes only the terminal's root record (herdr-core, herdr-app) it is that root record. It MUST clear the row when none wait and when it exits, and SHALL send its count again after each TTY item ends.

#### Scenario: Items wait
- **WHEN** the dashboard runs outside herdr and two items wait
- **THEN** it reports `blocked` with `2 waiting` under `id=forgectl-desk`

#### Scenario: Root-record host
- **WHEN** the dashboard runs on a host that takes only the root record and two items wait
- **THEN** it reports `blocked` with `2 waiting` as the root record, with no id

#### Scenario: A TTY item's own report
- **WHEN** a TTY item that ran forgectl ends while items still wait
- **THEN** the dashboard sends its waiting count again on its next scan

### Requirement: Waiting row in herdr
The dashboard MUST NOT report its waiting row when the herdr signal goes out (a herdr session with the herdr CLI found and `notify_herdr` on). In a herdr session where that signal is off, it SHALL report the row.

#### Scenario: herdr signal on
- **WHEN** the dashboard runs in a herdr session with the herdr CLI found and `notify_herdr` on
- **THEN** it reports no OSC 7501 waiting row

#### Scenario: herdr signal off
- **WHEN** the dashboard runs in a herdr session with `notify_herdr = false` and items wait
- **THEN** it reports the OSC 7501 waiting row
