## 1. Turn events

- [x] 1.1 Add the turn hooks to a claude worker's settings, with the launching forgectl's absolute path
- [x] 1.2 Record the worker's inbox socket from the event, and prefer it over the registry while it is the worker's
- [x] 1.3 Bound the flush an idle event runs
- [x] 1.4 Set `FORGECTL_BIN`, use it in the pi extension, and note another forgectl on the worker's `PATH`

## 2. Messages

- [x] 2.1 Add `--text` and `--file` to `surface send`, and use `--text` in the reply line
- [x] 2.2 Quote the harness's words in the expiry notice
- [x] 2.3 Document at-least-once delivery
- [x] 2.4 Test that `forgectl resume` strips the launching session's inbox

## 3. Docs

- [x] 3.1 Update `docs/herdr.md` and the messaging plan
