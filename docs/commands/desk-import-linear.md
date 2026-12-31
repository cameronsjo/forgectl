# `forgectl desk import-linear`

Records one [desk ask](desk.md) for each unchecked item of a Linear checklist issue. Run it again when the issue changes: items already imported are not added twice.

```sh
forgectl desk import-linear https://linear.app/acme/issue/ENG-12 < issue.md
forgectl desk import-linear https://linear.app/acme/issue/ENG-12 --file issue.md --dry-run
```

forgectl does not call Linear and keeps no Linear credential. Whoever can already read the issue supplies its description as markdown: an agent with a Linear connector, or you, by copying it.

## What becomes an ask

| In the issue | On the desk |
| --- | --- |
| `- [ ] text` | an ask titled `text`, as plain text |
| lines nested under the item, checkboxes included | the ask's steps |
| a title over 200 characters, or one with links or emphasis | the full line is also kept at the top of the steps |
| `- [x] text` | nothing; an unchecked item nested under it is still an ask |
| text in a code fence or a multi-line HTML comment | never an item or a heading; a comment that opens after other text on its line ends with that paragraph, so it does not hide the items after it |

The heading above an item picks the bucket: `Now`, `When you have 10 minutes` (soon), `Optional` or `Coming`. The bucket names work too, and a subheading keeps the bucket of the heading above it. Items under any other heading are left out and listed on stderr. `--bucket` imports those into the bucket it names.

## Running it again

An ask's first link is `ISSUE-URL#ask-KEY`. It opens the issue, and `KEY` identifies the item. The key is made only from the text of the item's own line, link targets included. The item's section, order, nesting, nested lines and ticked boxes play no part, so moving an item keeps its key. Rewording the line, or changing its letter case or a link in it, makes a new ask, and the old one stays until it is answered or withdrawn.

Items with the same text share a key. The first that has a bucket is imported, and the others are listed on stderr as skipped. Word them differently to ask each.

An item counts as imported whether its ask is open, answered or withdrawn. Such items are listed on stderr as already asked; reword one to ask it again. Ticking an item in Linear does not close its ask, and answering the ask does not tick the item.

The [open-ask limits](desk.md) hold. Items past them are reported as `left`, and a later run adds them.

## Flags and output

| Flag | Meaning |
| --- | --- |
| `--file FILE` | read the description from `FILE`; `-` (the default) is stdin, which must not be a terminal. At most 1 MiB |
| `--bucket BUCKET` | the bucket for items under no bucket heading |
| `--from NAME` | who is asking, as for `desk ask` |
| `--dry-run` | print what would be imported; records and creates nothing |
| `--json` | one object: `{issue, dry_run, added: [{id, bucket, title}], known: [{bucket, title}], left: [{bucket, title}], skipped: [{heading, title, reason}], empty}`; `reason` is `no_bucket` or `repeat`, and `empty` counts unchecked items with no text |

With `FORGECTL_DESK_ASKS_HOST` set, the import runs on that host, as `desk ask` does. That host needs a forgectl with this verb.

Exit codes: 0 imported, also when nothing was new; 1 the text has no checklist item, or items were left by a limit or a failed write; 2 a usage error.
