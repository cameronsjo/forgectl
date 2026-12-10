## Rules shared with the chief-of-staff worker brief

A chief-of-staff worker reads two prompts: forgectl's launch block (`internal/surface/worker/brief.go`) and a `brief.md` rendered from the cadence template `plugins/cadence-forge/skills/chief-of-staff/references/worker-brief.md`. That template's Authority, Shell rules and Report blocks are pasted into every brief, and several of their rules repeat the launch block. Two copies of a rule drift, and the model has to reconcile two wordings. Where one copy drops an exception (the operator's one approval or merge), the two contradict each other.

**The split rule.** A rule's home is forgectl's launch block when it must hold for every worker, whatever launched it: a drain worker, a `surface launch --brief`, or a chief-of-staff worker. A rule's home is the template when it is specific to a chief-of-staff run: the report file and how to wake the orchestrator, the wrap-up, naming the orchestrator, and the authority a particular operator grant gives.

**The exception: safety bans keep a second copy in the template.** The launch block cannot reach two kinds of chief-of-staff reader:

- **A worker after `/clear` or a compaction.** The launch prompt is gone from its context. It can reread `brief.md`, but it cannot reread the launch block.
- **A fix-up worker run as a subagent.** It never sees a launch block at all. The chief-of-staff skill pastes only its Shell rules block into the subagent's prompt. The Authority rules do not reach fix-up subagents today; cameronsjo/cadence#2733 tracks that gap.

A ban that guards an irreversible or outward-facing action, or that keeps an unattended worker from stalling, should still reach both readers. Today the Shell rules reach a fix-up subagent and the Authority rules do not. So the template keeps its own copy of each such ban. Every other shared rule lives in one place, and the other prompt keeps nothing or a one-line pointer.

The template's own copy of the approve-and-merge ban stays its short form ("do not merge, … approve"). It never restates forgectl's rule with the operator's exception, because a restatement that drops the exception contradicts the launch rule. The template already says this (`worker-brief.md` § Rules for every brief). The operator's own typed instruction for one named pull request outranks the short form (the worker brief's "Rules for every brief" section, `references/worker-brief.md`).

Template line numbers below are from the installed copy of the template at the time of writing (cadence-forge `43d8cc11`).

### Kept in both prompts, on purpose

| # | Rule | Launch block | Template line | Why the template keeps its copy |
|---|---|---|---|---|
| 2 | Never approve or merge a pull request | `ApproveMergeRule` (with the operator's exception) | Authority, 68 ("do not merge, … approve") | Irreversible and outward-facing. It must survive `/clear`. It does not reach fix-up subagents today (cameronsjo/cadence#2733). The template keeps the short form, never a restatement of the exception |
| 3 | Never post the review marker | `MarkerRule` | Authority, 68 ("post PR reviews or comments (… a review marker there reads as a review)") | A marker reads as a review the merge policy counts. The template keeps its broader no-reviews-or-comments ban, and the marker clause with it |
| 5 | Write nothing under `/tmp`, and never commit with `-F` reading a `/tmp` file | `CommandRules`, sentence 1 (covers the `/tmp` half; `CommandRules` never mentions `-F`, so the launch block covers the `-F` half only by implication: nothing is written under `/tmp`) | Authority, 70 | A `/tmp` write or a `-F /tmp/…` read stops an unattended worker at a prompt nobody answers. A fix-up subagent is just as unattended, but Authority does not reach it today (cameronsjo/cadence#2733) |
| 8 | No heredocs | `CommandRules`, sentence 1 (no heredocs at all) | Shell rules, 82 (never pipe one into an interpreter; write the script to a file) | A heredoc whose quoting breaks leaves an interpreter waiting on stdin for ever. The template's narrower form, with its remedy, stays in the worker brief and in every subagent copy |
| 4 | Commit messages with `-m` per paragraph, trailers with `--trailer` | `CommandRules`, sentence 3 | Authority, 70 | Same sentence as row 5 in the template. Subagents commit too, but Authority does not reach them today (cameronsjo/cadence#2733). The template keeps it whole |

### One home, with a pointer or nothing in the other prompt

| # | Rule | Launch block | Template line | Home | The other prompt keeps |
|---|---|---|---|---|---|
| 1 | Follow-ups come from the same sender, in a forgectl or hc tag | `LaunchPreamble`, sentence 3 | opening line, 38 | launch | Template: its orchestrator-naming line, which names the session and terminal. It may drop "in a forgectl, hc or herdr-bridge envelope" |
| 6 | A scratch file (a message, notes) goes in the worktree and is not committed | `CommandRules`, sentence 2 | Authority, 70 ("put any needed notes inside this worktree and do not commit them") | launch | Template: its clause stays, because it sits in row 5's sentence and gives the alternative to a `/tmp` file. The Report block's "remove any scratch notes" (line 93) is close-out and stays too |
| 7 | Producer-tuple trailers come from forgectl and are passed as written | `ProvenanceNote` | Authority, 70 ("the producer-tuple trailers forgectl provides") | launch | Template: its existing pointer phrase, unchanged |
| 9 | End the final message with the `REPORT <marker>:` line | `Compose` instruction | Report, 93 | launch | Template: its existing one-line pointer, unchanged |

### Rules that stay where they are

- **Launch block only:** the assignment notice (`LaunchPreamble`, sentences 1, 2 and 4), the rule list header, and the command rules' every-mode clause and reason.
- **Template only:** the report file contract, the wake-up (`forgectl surface send`, then `SendMessage`), the wrap-up brief, naming the orchestrator, `working-with-chief-of-staff`, and the rest of the Authority block. That covers no ready flip, force-push, rebase, tags, releases, thread resolution, issues or messages, merging rather than rebasing to update a branch, no `rex` or agent launches, and stopping for a product decision. It also covers the other Shell rules: time limits, nothing left running, and skipping a missing linter.

### Effect on each prompt

- **Launch block:** every shared rule must hold for every worker, so none moves out. Its text changes only in this change's trim. The envelope tests pin every control.
- **Template:** the safety bans stay as they are (the five kept rows). The trim there is small: at most row 1's envelope list. The separate cadence change should not remove rows 2 to 5 or 8.
- **`working-with-chief-of-staff` skill:** it also restates the review-marker ban (row 3). A worker can reread that skill after `/clear` too, so the copy is redundant but harmless. Leave it.
