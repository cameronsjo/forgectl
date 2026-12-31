## Decisions

### No value where it can be read back

A new value is made in memory or taken from a no-echo prompt, stdin or the clipboard. It goes to one place, the SOPS writer that `env set --sops` already uses. It is never an argument, and every string a replacement prints or returns is built from names and fixed text.

The old value is never read here. To test the old and the new one, `creds replace` hands the repository's verify script a name and an encrypted file, and the script pipes that one value from `sops` to the service.

### The catalogue lives in the repository

Who has to act to replace a credential, where a new one is made and when it expires are facts about the repository, and they belong in its history. forgectl is public, so nothing about one estate goes in its code either.

The catalogue on `origin/main` decides, not the operator's checkout, which can be old.

### A scratch worktree of main

The operator's checkout may be dirty or on another branch. The edit happens in a temporary worktree of `origin/main`, which is removed on every path out, a cancel included.

### When main moves, write again

SOPS rewrites its MAC and its date on every edit, so two credential changes always conflict, and a merge of the two can't be right. When GitHub reports a conflict, the pull request is closed and the same value is written on top of the new `main`, up to three times.

### One question

The operator says yes once, before the pull request opens and after the service has accepted a pasted value. A second question at the merge would make the operator wait at the terminal for the checks.

### Putting the old one back

If the service refuses the new value after the deploy, the encrypted file goes back to its earlier bytes through the same checks. That is right only while nobody else has changed the file, so it is refused otherwise, and the error says so.

### Dates from blame

`git blame` gives each line's last commit in one call. A commit that was the last to touch twelve or more slots re-encrypted them, so its date reads "or earlier".

## Risks

- The verify and deploy scripts run with the operator's rights. They come from `origin/main`, never from a branch.
- A credential whose service has no test goes live untested. The question says so before the yes.
- `gh` merges with the operator's login. It pins the commit it pushed, so a commit someone adds to the branch stops the run.
