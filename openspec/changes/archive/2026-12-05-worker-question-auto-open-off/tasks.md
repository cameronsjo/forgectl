## 1. Worker environment

- [x] 1.1 Test: a claude worker carries exactly `FAMILIAR_QUESTION_AUTO_OPEN=0` over an inherited and a profile value; a person-facing launch and a codex worker carry none.
- [x] 1.2 Set it in `buildEnv` for claude workers, beside `FORGECTL_DRAIN_WORKER`.
