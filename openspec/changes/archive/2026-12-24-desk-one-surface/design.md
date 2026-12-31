## Context

The dashboard runs a script on one key, `y`. Its guards assume every row it moves between is a script or a run. Asks join the same list, and an ask can leave it at any moment: its agent withdraws it, or the operator answers it on the web page.

## Decisions

- **Asks sit after the pending scripts.** Everything that needs the operator comes first, and the desk still opens on a waiting script.
- **An ask row has no sha256.** `y` is dropped before any other handling when an ask is selected, and the row could not pass the hash check anyway.
- **An ask is watched like a waiting script.** When a scan replaces the ask under the cursor with a script, the next `y` refuses once, as it does when one script replaces another.
- **Answering an ask counts as the operator's own move.** The cursor's landing on a script afterwards starts the one-second landing window, as a skip does.
- **`enter` confirms done, not a second `d`.** An answered ask leaves the list and the next takes its place, so a held `d` that also confirmed would mark every ask done, and done has no undo.
- **An answer being recorded does not block `y`.** Telling the agent can take seconds.
- **An asks log that cannot be read is said under the header.** Scripts still show and run.

## Risks

- An ask selected when a script arrives keeps the cursor, so `y` does nothing until the operator moves to the script.
