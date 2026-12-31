## 1. Cache

- [x] 1.1 Store one entry per query, host and login, with private modes, an atomic replace and a lock
- [x] 1.2 Serve fresh, refetch stale under the lock, keep the last good result on failure
- [x] 1.3 Skip the cache when a token variable picks the account

## 2. Verbs

- [x] 2.1 Read `pr dash`, `status` and `projects list` through it, with `--refresh`
- [x] 2.2 Show the age and the cause in the text views and the JSON
- [x] 2.3 Keep every read that is acted on live, and test it

## 3. Docs

- [x] 3.1 Update the command pages, the README roster and the specs
