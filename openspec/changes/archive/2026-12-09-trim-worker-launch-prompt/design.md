## Rules shared with the chief-of-staff worker brief

A chief-of-staff worker reads two prompts: forgectl's launch block (`internal/surface/worker/brief.go`) and a `brief.md` rendered from the cadence template `plugins/cadence-forge/skills/chief-of-staff/references/worker-brief.md`. That template's Authority, Shell rules and Report blocks are pasted into every brief, and several of their rules repeat the launch block. Two copies of a rule drift. They also make the model reconcile two wordings, and when one copy drops an exception (the operator's one approval or merge) the two contradict each other.

**The split rule.** A rule lives in forgectl's launch block when it must hold for every worker, whatever launched it: a drain worker, a `surface launch --brief`, or a chief-of-staff worker. A rule lives in the template when it is specific to a chief-of-staff run: the report file and how to wake the orchestrator, the wrap-up, naming the orchestrator, and the authority a particular operator grant gives. The other prompt keeps nothing, or a one-line pointer.

Template line numbers below are from the installed copy of the template at the time of writing (cadence-forge `43d8cc11`).

### The duplicated rules

| # | Rule | Launch block | Template | Home | The other prompt keeps |
|---|---|---|---|---|---|
| 1 | Follow-ups come from the same sender, in a forgectl or hc tag | `LaunchPreamble`, sentence 3 | opening line, 38 | launch | Template: its orchestrator line, which names the session and terminal; drop "in a forgectl, hc or herdr-bridge envelope" |
| 2 | Never approve or merge a pull request (and the operator's one exception) | `ApproveMergeRule` | Authority, 68: "Do not merge, …, approve" | launch | Template: drop "merge" and "approve" from line 68 and add the pointer "Approving and merging: forgectl's launch rule governs." |
| 3 | Never post the review marker | `MarkerRule` | Authority, 68: "post PR reviews or comments (… a review marker there reads as a review)" | launch, for the marker | Template keeps the broader ban on PR reviews and comments with its reason ("you post as the operator's account") and drops the review-marker clause |
| 4 | Commit messages with `-m` per paragraph, trailers with `--trailer` | `CommandRules`, sentence 3 | Authority, 70 | launch | Template keeps explicit paths (`-- <paths>`) and the push-then-`ls-remote` check, with the pointer "following forgectl's command and trailer rules" |
| 5 | Write nothing under `/tmp`; never `-F` with a `/tmp` file | `CommandRules`, sentence 1 | Authority, 70 | launch | Template: nothing |
| 6 | Notes go in a file inside the worktree and are not committed | `CommandRules`, sentence 2 | Authority, 70 | launch | Template keeps the Report block's "remove any scratch notes you created" (line 93), which is about close-out |
| 7 | Producer-tuple trailers come from forgectl, passed as written | `ProvenanceNote` | Authority, 70: "the producer-tuple trailers forgectl provides" | launch | Template: nothing beyond the pointer in row 4 |
| 8 | No heredocs | `CommandRules`, sentence 1 (no heredocs at all) | Shell rules, 82 (never pipe one into an interpreter, write the script to a file instead) | launch, for workers | Template drops the bullet from the worker brief's Shell rules, but keeps it in the copy it pastes into a fix-up subagent's prompt: a subagent never sees the launch block |
| 9 | End the final message with the `REPORT <marker>:` line | `Compose` instruction | Report, 93: "If forgectl's launch or follow-up prompt also asks for a `REPORT <marker>:` line, still end your final chat message with that line." | launch | Template keeps its one-line pointer as it is |

### Rules that stay where they are

- **Launch block only:** the assignment notice (`LaunchPreamble`, sentences 1, 2 and 4), the rule list header, and the reason given for the command rules.
- **Template only:** the report file contract, the wake-up (`forgectl surface send`, then `SendMessage`), the wrap-up brief, naming the orchestrator, `working-with-chief-of-staff`, and the rest of the Authority block. That covers no ready flip, force-push, rebase, tags, releases, thread resolution, issues or messages, merging rather than rebasing to update a branch, no `rex` or agent launches, and stopping for a product decision. It also covers the other Shell rules: time limits, nothing left running, and skipping a missing linter.

### Effect on the launch block

Every duplicated rule's home is the launch block, because each must hold for every worker, and none of them is specific to a chief-of-staff run. So nothing moves out of the launch block, and its text does not change beyond this change's trim. The envelope tests keep pinning every control. The template is where the duplicates are trimmed, in a separate cadence change that follows this table.

The `working-with-chief-of-staff` skill restates row 3 as well ("Never post PR reviews or `cadence-review` markers"). The same cadence change should cut that to a pointer to the launch rule and keep only the ban on PR reviews.
