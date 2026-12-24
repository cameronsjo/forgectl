## ADDED Requirements

### Requirement: Claude workers report their turns
A claude worker launched from a Claude session SHALL run `forgectl surface event --harness claude` when a prompt is submitted and when a turn stops, through hooks in its `--settings` that name the launching forgectl by absolute path. The operator's own hooks MUST still run. A worker with no coordinator, and a codex or pi worker, MUST get no such hook. A path that cannot be quoted for a shell SHALL be a note on stderr and no hook.

#### Scenario: Watched worker goes idle
- **WHEN** a coordinator runs `forgectl surface send w1 "next task" --watch` and the claude worker `w1` finishes its turn
- **THEN** the coordinator's inbox gets one notice from forgectl that `w1` is idle

### Requirement: Turn events do not stall the worker
The flush an idle event runs SHALL start no delivery once 5 seconds have passed, and SHALL deliver forgectl's own notices before other messages. The event MUST wait at most 15 seconds for the mailbox; when it cannot queue a notice, the watcher MUST stay subscribed. What is left MUST stay queued for the next verb.

#### Scenario: Slow recipient
- **WHEN** several messages are due and the first delivery takes 5 seconds
- **THEN** the event delivers that one, exits, and leaves the others queued

### Requirement: Turn events belong to one launch
A worker launch from a Claude session MUST put a fresh id on the roster row and in the worker's environment as `FORGECTL_WORKER_LAUNCH`. A turn event whose id is not the row's MUST change nothing and exit 0.

#### Scenario: Two live workers with one name
- **WHEN** an older worker `w1` ends a turn after a newer `w1` launched from the same coordinator in another repository
- **THEN** the newer worker's inbox socket, state and watchers are unchanged

### Requirement: Worker inbox socket
A claude worker's turn event SHALL record its session's inbox socket in the roster, and `surface send` MUST deliver there while it answers. forgectl MUST look the worker up in the session registry instead when the socket does not answer, or when the registry gives it to a session with another name in another directory.

#### Scenario: Worker under another config dir
- **WHEN** a worker launched with `--profile` has started a turn and the coordinator sends it a message
- **THEN** the message is posted to the worker's inbox

#### Scenario: Mail that backed off while the worker started
- **WHEN** a message to a claude worker is queued, waiting for its next retry, and the worker's turn stops
- **THEN** the event delivers it without waiting for the retry time

### Requirement: Launching forgectl named to the worker
A worker launch from a Claude session MUST set `FORGECTL_BIN` to the launching forgectl's absolute path. It SHALL print a note on stderr when the first `forgectl` on the worker's `PATH` is another file or there is none, except for a read-only worker, which has no shell.

#### Scenario: Older forgectl first on PATH
- **WHEN** a worker launches and another forgectl is first on its `PATH`
- **THEN** the launch notes both paths, and the worker still starts

### Requirement: Literal and file message sources
`surface send` SHALL take `--text`, never read as a file or stdin, and `--file`, a path or `-` for stdin, each in place of the second argument. More than one source MUST exit 2 and send nothing. The reply line in a delivered message SHALL use `--text`.

#### Scenario: Reply that starts with an at sign
- **WHEN** a worker runs `forgectl surface send coordinator --text '@alice asked for a rebase'`
- **THEN** that text is delivered and no file is read

### Requirement: Expiry notice quotes the harness
The notice a sender gets for an expired message SHALL quote the last attempt's detail and say it is not an instruction. A message that was never attempted MUST get a notice with no detail.

#### Scenario: Expired after a pi error
- **WHEN** a message expires after pi refused it with its own error text
- **THEN** the notice shows that text in quotes, named as possibly the recipient harness's words
