## Context

The roster row a launch writes already ties a worker's name to one coordinator and one launch, and a claude worker already runs `forgectl surface event` from its own hooks. Both are reused, so nothing polls.

## Decisions

- **The owner is a session id on the worker's row, not on the coordinator's.** The feed is named by session id, and a ledger is keyed by inbox socket. A row keeps the id that launched it whatever session later uses the ledger.
- **`done` is the brief's REPORT line, counted once by its marker.** The marker is compared with the last one this worker reported, not with the brief record: the worker's environment can name another state directory than the coordinator's, so the hook cannot rely on finding that record. A worker could write a REPORT line it was not asked for; the reader is told to check the report either way.
- **`blocked` means a person or the coordinator has to act.** It covers an open dialog, a turn an API error ended, and a program that ended with an error.
- **The launch wrapper reports a crash.** A harness that dies runs no hook. The wrapper already waits for it and knows its exit code. It writes nothing to its terminal and gives up after 5 seconds.
- **A closed terminal is silent.** The coordinator closes its workers, so SIGHUP and SIGTERM are not news to it.
- **The store is found from the ledger's path**, which lies in the coordinator's state directory.
