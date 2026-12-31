## 1. Run reviews on herdr-core

- [x] 1.1 Add the hc review host on the surface launch path; use it in every command that builds a pr client
- [x] 1.2 Record the host, core, terminal and creation time; keep them on launching and parked records
- [x] 1.3 Give every review its own state in `pr list` and `pr repair`; end finished terminals in teardown
- [x] 1.4 Keep tmux only for reviews an older forgectl started
- [x] 1.5 Compare the hc and tmux launches setting by setting for both reviewers
- [x] 1.6 Update docs, README, help text and this spec
- [x] 1.7 Fix the review findings: find the core from any shell, skip other machines' terminals, print finished reviews, scrub the reviewer's environment, and show each record its own state
