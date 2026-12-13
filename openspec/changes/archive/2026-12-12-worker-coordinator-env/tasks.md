## 1. Launch wiring

- [x] 1.1 Test: the environment an hc worker launch produces names the worker and the launcher's ledger, and `surface send coordinator` run with it reaches the launcher's inbox.
- [x] 1.2 Test: a launcher that is not a Claude session gives its worker neither variable and writes no ledger.
- [x] 1.3 Register the coordinator and the worker in the mail roster before the start, and set `FORGECTL_WORKER` and `FORGECTL_LEDGER`.
- [x] 1.4 Refuse the reserved worker names `coordinator` and `forgectl`.
- [x] 1.5 Document it in `docs/herdr.md`.
