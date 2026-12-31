## ADDED Requirements

### Requirement: Several sessions in one resume
`forgectl resume` SHALL accept several filters and resume every session they name, each session once. When each filter matches exactly one session it MUST NOT open a picker. When any filter matches several, the matches of all filters SHALL be offered together: in the picker on a terminal, otherwise as candidate rows with exit 1. A filter that matches nothing MUST exit 1 naming it, and an empty filter among several MUST exit 2; neither resumes anything.

#### Scenario: Two ids
- **WHEN** the operator runs `forgectl resume <id-a> <id-b>`
- **THEN** both sessions open in herdr-app tabs and no picker is shown

#### Scenario: Another session's folder holds the id
- **WHEN** a filter is one session's whole id and another session's folder contains that id
- **THEN** only the session with that id matches

#### Scenario: One filter matches nothing
- **WHEN** one of three filters matches no session
- **THEN** the command exits 1 naming that filter and opens nothing

### Requirement: Picker selects one or more sessions
The interactive picker SHALL toggle the session under the cursor with Space and confirm with Enter. Enter with nothing toggled MUST choose the session under the cursor. Two sessions MUST NOT toggle together because their rows read the same.

#### Scenario: Plain Enter
- **WHEN** the operator moves to a session and presses Enter without toggling any
- **THEN** that session resumes in place

#### Scenario: Three toggled
- **WHEN** the operator toggles three sessions and presses Enter
- **THEN** each of the three opens in its own herdr-app tab

### Requirement: Batch resume opens herdr-app tabs
Two or more sessions, or any number with `--herdr`, SHALL each open through `herdr-app do tab.new` in the session's working directory, in the space that was selected when the run began. A selected space on another machine MUST be refused. Only the first tab opened SHALL take focus. One session without `--herdr` MUST replace the process as before.

#### Scenario: Focus
- **WHEN** four sessions open
- **THEN** the first `tab.new` carries `"focus":true` and the other three `"focus":false`

#### Scenario: A space on another machine
- **WHEN** the selected herdr-app space lives on another machine
- **THEN** the command refuses and opens nothing

### Requirement: A tab carries the resume flags
Each tab's argv MUST be an array running this forgectl's `resume <id>`, carrying `--keep-permission-mode`, `--fork` and `--no-danger` when the caller's run had them. It SHALL also carry the caller's `CLAUDE_CONFIG_DIR`, `XDG_CONFIG_HOME` and `FORGECTL_CLAUDE_BIN` when set. Nothing MUST be typed into an existing terminal.

#### Scenario: Permission mode
- **WHEN** a batch runs with `--keep-permission-mode`
- **THEN** every tab's argv carries `--keep-permission-mode`

### Requirement: A batch is checked before any tab opens
Every check a single resume makes SHALL run for every session before the first tab opens. If any session is refused, no tab MUST open, each refusal SHALL be printed on stderr, and the exit code SHALL be 2 when any refusal carries 2, otherwise 1. A tab that herdr-app fails to open MUST NOT stop the others; the run then exits 1 and prints the command that resumes that session by hand, shell-quoted and never cut.

#### Scenario: One session still running
- **WHEN** one of three chosen sessions is still running and `--fork` is not set
- **THEN** no tab opens and the exit code is 2

#### Scenario: One tab fails
- **WHEN** herdr-app fails to open the second of three tabs
- **THEN** the third still opens and the exit code is 1

### Requirement: Batch dry run
With `--dry-run`, a resume that would open tabs SHALL print each session's id, name, folder and tab argv, say when `allow_danger` applies in the tab, open nothing, and exit with the code the real run's checks would give.

#### Scenario: Plan two sessions
- **WHEN** the operator runs `forgectl resume --dry-run <id-a> <id-b>`
- **THEN** stdout shows both argvs and herdr-app is asked only for its command list and its layout

### Requirement: A first prompt goes to one session in place
A prompt after `--` MUST be refused with exit 2 when `--herdr` is set, when several filters are given, or when several sessions are picked.

#### Scenario: Prompt with two filters
- **WHEN** the operator runs `forgectl resume a b -- "check the drift"`
- **THEN** the command exits 2 and resumes nothing
