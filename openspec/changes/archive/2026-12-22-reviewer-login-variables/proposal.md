## Why

The Claude reviewer loads no settings file, so it knows only the login variables forgectl passes on. That list named Bedrock, Vertex and Foundry. A login through Bedrock's Mantle endpoint, Claude Platform on AWS, a client certificate or a strict gateway was dropped, and the review could not start.

## What Changes

- The Claude reviewer keeps every documented Claude Code variable that picks a provider, signs in, or gets requests through a gateway or proxy.
- The key, token and profile files that the Claude, Anthropic, Google, AWS and Azure login variables listed in `docs/commands/pr.md` name, and `~/.config/anthropic`, are denied to the reviewer's tools and commands. A value that cannot be denied, such as a relative path, is unset.
- Follows the move of reviews to herdr-core in cameronsjo/forgectl#1754.

## Impact

- Surfaces: `pr <ref>`, `pr local`, `pr pick` with the Claude reviewer.
- Docs: `docs/commands/pr.md`.
