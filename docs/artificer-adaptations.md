# Artificer adaptations

How this project bends the Artificer design system, and why. Each entry mirrors a
feedback issue filed upstream.

## A1 — pinned, verified vendor script

- **Dated:** 2026-08-31 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** `scripts/vendor-artificer.sh` wraps `npx @cameronsjo/artificer vendor` with a pinned version, provenance verification, and an advisory `--check` mode, rather than calling the raw command directly. After vendoring it also copies `artificer.css` and the fonts that file names into `internal/artificerassets`, the copy the binaries embed, and `--check` fails when the two differ.
- **Why necessary:** the bare `npx` invocation has no repeatability or provenance guarantee on its own.
- **Upstream issue:** #448 (filed via this skill)
- **Retire when:** cameronsjo/artificer-design-system#447 ships a native `vendor --check` flag covering the same ground.

## A2 — version-ledger gap workaround (0.23.0/0.25.0)

- **Dated:** 2026-08-31 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** cross-checked primitives' own `minted` fields instead of trusting `versions{}` alone, because `versions{}` has no entry for 0.23.0 or 0.25.0.
- **Why necessary:** a version-boundary walk keyed only on `versions{}` silently skips releases with no ledger entry, even when they mint primitives or are the current release.
- **Upstream issue:** #448 (filed via this skill)
- **Retire when:** `versions{}` gets entries for every real release.

## A3 — manual adoption sweep for signal-less mints

- **Dated:** 2026-08-31 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** manually inspected consumer usage of colophon, masthead, bar-meter, diagram-flow, spine-phase, and workbench instead of grepping for `adoption.signals[]`.
- **Why necessary:** all six primitives minted in this upgrade window carry zero adoption signals, so the mandated sweep has nothing to search for.
- **Upstream issue:** #448 (filed via this skill)
- **Retire when:** new mints ship with populated `adoption.signals[]`.

## A4 — `field__label` class cleanup deferred (retired 2026-09-25)

- **Dated:** 2026-08-31 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** forgectl's docs shell template uses class `field__label`, which was never an `artificer.css` class (the system styles `.field > label` via a child selector).
- **Why necessary:** N/A — this is forgectl's own bug, not an Artificer gap; flagged upstream only because it shows an upgrade-verification class list built from a template can overclaim without a canonical class inventory to check against.
- **Upstream issue:** #448 (filed via this skill)
- **Retire when:** forgectl fixes its own template to drop the unused class.
- **Retired:** 2026-09-25. The filter box is now Artificer's `.search` primitive with an `.sr-only` label; `field__label` is gone from the template.

## A5 — terminal palette consumed from `_palette.json`, not `tokens.json`

- **What diverges:** forgectl's TUI and CLI colours come from `themes/_palette.json` in the design-system repo, not from the `tokens.json` shipped on npm alongside the web assets. Both are vendored; they are different palettes and they disagree — `brandPurple` is `#9070d0` in one and `#5a3a9a` in the other.
- **Why necessary:** `tokens.json` is the WEB palette. `_palette.json` is the terminal one, and it is what already generates the design system's ghostty, tmux, gitmux and cmux themes. forgectl runs inside a tmux pane under Ghostty; drawing from the web palette would make it the one thing on screen not matching its own status bar. The design system treats the split as intentional (`$notes.brandPurpleSurfaceSplit`): the same hue has two jobs, and only one is foreground text.
- **How it is consumed:** `scripts/vendor-artificer.sh` fetches both artifacts and fails when their `$version` values diverge. The palette is not on npm — `themes/` is repo-only — and that repo is private with no tags, so the fetch is `gh api` at a pinned commit SHA rather than an unauthenticated URL at a tag. `internal/theme/artificer_gen.go` is generated from it; a test fails if the two drift.
- **Role mapping:** seventeen roles, documented with their palette keys in [`docs/commands/theme.md`](commands/theme.md). Three are worth noting because the obvious name is wrong: `danger` is `urgentText` and not bare `urgent` (which fails AA as text at ~2.27:1 on the dark background), `onaccent` is `ink` in **both** modes, and there is no `urgentFill` token — bare `urgent` is the fill hue.
- **Upstream issue:** none filed. A forgectl target in `themes/build.mjs` would be the canonical shape, but it needs a delivery channel for the terminal palette that does not exist yet; the pinned fetch gets the same bytes today.
- **Retire when:** the design system publishes `_palette.json` on npm, or gains a Go target that generates this file directly.

## A6 — shell-template patches for two Artificer 0.25.0/0.26.0 bugs

- **Dated:** 2026-09-25 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the docs shell template restates two rules that belong in `artificer.css`: `pre` and everything inside `pre`/`code` hold `--font-mono` on a `.surface-document`, and the `.search` input's own focus ring is suppressed so only the box border shows focus.
- **Why necessary:** `.surface-document *` set the prose face on chroma's token `<span>`s, so code-block columns drifted; and `.search` drew two nested accent rings on keyboard focus.
- **Upstream fix:** `cameronsjo/artificer-design-system` branch `claude/forgectl-docs-serve-ux-7kcvjz`, commit `ba42053`, with a Playwright regression guard. Unreleased as of 0.26.0.
- **Retire when:** the vendored Artificer version includes that commit. Delete the two template rules marked "A6" and the `.doc-body pre` font rule.
- **Retired, 2026-12-29:** Artificer 2.0.0 includes both fixes, so both template rules are gone. Code tokens stay in the code face and the search field shows one ring without them.

## A7 — `mark` and `.tag` styles for Obsidian vault flavour

- **Dated:** 2026-09-29 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the docs shell template styles `.doc-body mark` (a highlight wash from `--attention`) and `.doc-body .tag` (a pill-shaped mono chip on `--accent` and `--border`) for the `==highlight==` and `#tag` syntax vault roots render (forgectl#444).
- **Why necessary:** Artificer has no highlight or inline-tag primitive. Its `.chip` is the nearest, but it carries hover and `aria-pressed` states and a 44px touch min-height, which would break a line of prose.
- **Upstream issue:** none filed yet. Candidate for an upstream inline-tag and highlight primitive.
- **Retire when:** the vendored Artificer ships an inline tag and highlight treatment. Delete the two template rules under "Obsidian inline flavour" and adopt the upstream classes.

## A8 — non-interactive `.status-chip` for the properties block

- **Dated:** 2026-09-29 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the properties block renders the frontmatter `status` value as `<span class="status-chip">`, styled by one template rule, and not as Artificer's `.chip`.
- **Why necessary:** `.chip` is an interactive control. It sets `cursor: pointer`, a border and hover states, and under `@media (pointer: coarse)` a `min-height` and `min-width` of 44px. Measured at 375px with touch, the status label rendered 44px tall. It is a static label, not a control. The local rule keeps `.chip`'s look: the 1px `--border` border, `--font-interface` at weight 500, `white-space: nowrap`, with the tinted accent fill the properties block already used.
- **Upstream issue:** none filed. Candidate for a non-interactive label primitive; `.badge` is the nearest but is solid-filled.
- **Retire when:** the vendored Artificer ships a non-interactive label primitive with this tinted look. Delete the `.status-chip` rule and adopt the upstream class.

## A9 — `.callout.note` restates the inherited body size and colour

- **Dated:** 2026-09-29 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the docs shell template sets `font-size: inherit; color: inherit` on `.callout.note`.
- **Why necessary:** the callout tier class `note` collides with Artificer's global `.note` rule (`artificer.css:385`: `color: var(--fg-secondary); font-size: var(--t-label-sm-size)`). Note-tier callout body text measured 11.4px against 15.2px for the other tiers.
- **Upstream issue:** none filed. Artificer's `.note` is unscoped, so any consumer class named `note` inherits it.
- **Retire when:** Artificer scopes `.note`, or the callout tier class is renamed. Delete the two declarations.
- **Status, 2026-12-26:** still needed on Artificer 2.0.0, where `.note` is unscoped too.

## A10 — `.wikilink-miss` style for unresolved vault wikilinks

- **Dated:** 2026-09-29 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the docs shell template styles `.doc-body .wikilink-miss` (a dashed underline in `--urgent-text`) for a vault `[[wikilink]]` that did not resolve, and gives the `span` form a help cursor for its hover reason (forgectl#444).
- **Why necessary:** Artificer has no broken-link primitive. A miss has to read as different from a working link at a glance, and a plain link colour would hide it.
- **Upstream issue:** none filed yet. Candidate for an upstream broken-link treatment.
- **Retire when:** the vendored Artificer ships a broken-link style. Delete the two template rules marked "A10" and adopt the upstream class.

## A11 — KaTeX output inherits its own face

- **Dated:** 2026-09-29 · app @ pre-1.0 · Artificer @ 0.25.0
- **What diverges:** the docs shell template sets `.katex * { font-family: inherit; }` (forgectl#587).
- **Why necessary:** the same `.surface-document *` rule as A6. KaTeX sets `KaTeX_Main` on `.katex` and lets digits, operators and upright text inherit it, but the universal selector overrode the inheritance, so those glyphs drew in the body face beside italic variables in `KaTeX_Math`. Measured in Chromium: every digit in rendered math computed to `"iA Writer Quattro V", …` before the rule and to `KaTeX_Main` after it.
- **Upstream issue:** none filed. The A6 upstream fix covers `pre` and `code` only.
- **Retire when:** Artificer stops setting the prose face through a universal selector inside `.surface-document`. Delete the rule marked "A11".
- **Status, 2026-12-26:** still needed on Artificer 2.0.0, which keeps the `.surface-document *` rule.

## A12 — no bare-element rules for things Artificer styles

- **Dated:** 2026-12-26 · app @ 0.75.0 · Artificer @ 2.0.0
- **What diverges:** nothing now; this records a trap. Artificer 2.0 puts all its component rules in `@layer components`. The shell template's `<style>` is not in a layer, so any rule in it wins over any Artificer rule for the same property, whatever the specificity. The template's old `a { color: var(--accent); }` lost to `.sidenav a` on 0.25.0 and beats it on 2.0, which turned every sidebar link and the wordmark gold. The rule is gone: Artificer sets the same link colour itself.
- **Why necessary:** the same reversal applies to a class name both sides use. `.callout` is one, so the template sets all four of its edges instead of only the left one.
- **Upstream issue:** none; layering is a documented 2.0 change.
- **Retire when:** the shell's own styles move into a layer below Artificer's.
