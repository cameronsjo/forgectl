## Why

The Claude reviewer is denied reads of credential stores by the path each one is known by. Claude Code follows a link that is the store itself, but not a link inside a store. With `~/.kube/config` linked from a dotfiles folder, the reviewer could read the real file there. Fixes cameronsjo/forgectl#1769.

## What Changes

- The reviewer's permission rules and its sandbox also deny the real location of every symlinked store and of every link inside a store.
- A review is refused when that location cannot be denied: its path holds a pattern character, it holds a directory the review works in, or the stores hold too many files to search.

## Impact

- `internal/pr`.
- `docs/commands/pr.md`.
