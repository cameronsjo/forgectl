# forgectl creds — see every credential by name, and replace one from start to finish

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

`forgectl creds` works on a repository that keeps its credentials in SOPS files. It shows names, never values, and the list decrypts nothing.

```sh
forgectl creds                               # a screen on a terminal, the table elsewhere
forgectl creds list [--group you] [--json]   # every credential: group, last change, expiry, what reads it
forgectl creds show <name> [--json]          # one credential
forgectl creds replace <name>                # new value, pull request, merge, deploy, test
#   --clipboard   take the value from the clipboard
#   --pr-only     open the pull request and stop; nothing goes live
#   --yes         don't ask before it goes live; pipe the value in, or use --clipboard
#   --dry-run     say what would happen
```

It uses the repository that holds the current directory. `--repo <path>` or `FORGECTL_CREDS_REPO` names another.

## The screen

| Key | What it does |
|---|---|
| `↑` `↓` | move |
| `tab` | next group: all, needs you, by itself, remove, locked, setting |
| `/` | filter by name, or by what reads it |
| `enter` | replace the selected credential |
| `q` | quit |

The `replace` column says `one step` where `enter` works, `by hand` where more than one place has to change, and `locked` or `on hold` where it is refused.

A date with `<` in front means "that day or earlier". Git can't see past a commit that re-encrypted many slots at once.

## What `replace` does

1. It makes the new value, or takes yours from a no-echo prompt, piped stdin or `--clipboard`.
2. It tests a pasted value at its service. If the service says no, nothing has changed.
3. It writes the value into a scratch checkout of `main`, and checks that only that slot moved.
4. It asks you once, then opens a pull request on a `creds/` branch.
5. It merges when the required checks pass, and has the change deployed.
6. It tests that the new value works and the old one is refused.

If the service refuses the new value after the deploy, the old one goes back the same way. If another change to the file merges first, the same value is written again on top of it.

When it stops early, the error says how far it got: nothing changed, the pull request is open, or it is merged and may not be live. If the old value can't be put back, it says to treat the refused one as live, and which pull request holds the old one.

Two slots with the same name are refused, because the wrong one could be changed.

## What the repository needs

**`credential-catalog.yaml`** at its root, with one line for each name in each SOPS file:

```yaml
version: 1
after: Run the backup script.   # optional: said after a replacement goes live
stores:
  secrets.sops.yaml:
    app.session_key: {who: self, change: slot, make: hex32}
    app.provider_key: {who: you, change: slot, from: "Example, Settings, API keys", expires: 2027-03-01}
    app.storage_key: {who: locked, note: The database is unreadable without it.}
```

| Field | Meaning |
|---|---|
| `who` | `self`: nothing to paste. `you`: made somewhere else. `remove`: on its way out. `locked`: never from here. `setting`: not a secret |
| `change: slot` | a new value and a deploy are the whole change. `replace` refuses a name without it |
| `make: hex32` | make 32 random bytes as hex |
| `from` | where to make a new one |
| `expires` | a date |
| `hold` | why it must not be replaced yet |
| `note` | what a replacement breaks for a moment |

**Two scripts**, which `replace` takes from `main`:

- `scripts/creds/verify.sh <name> <sops-file>` tests the value in that file at its service. It exits 0 when accepted, 3 when refused, 4 when there is no test for the name, and anything else when it can't tell. It must print no value.
- `scripts/creds/deploy.sh <commit>` starts a deploy and returns 0 once that commit is live.

`replace` also needs `sops` and `gh` on `PATH`, and an age key. When none is configured, it uses `~/.config/sops/age/keys.txt` if that file exists.

## `--json`

`list` emits `{"credentials":[{"name","store","group","used_by","changed","changed_or_earlier","expires","replaceable","how","note"}]}`, and `show` emits one such object. `changed` is null when Git doesn't know.

`replace --json` emits `{"name","stage","pull_request","new_value","old_value","next","error"}`:

- `stage` is `dry_run`, `nothing_changed`, `pull_request_open`, `merged`, `live` or `put_back`
- `new_value` and `old_value` are `accepted`, `refused`, `no_test` or `unclear`

It exits 0 only when the change got as far as you asked. It exits 130 when you say no at the question, and 2 when nobody can be asked and no flag says how far to go, or when `--yes` or `--json` leaves it without a value.
