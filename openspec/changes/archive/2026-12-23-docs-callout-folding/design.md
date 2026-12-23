## Context

Plain callouts are built after the sanitizer: `transformCallouts` finds `<blockquote><p>[!type]` in the sanitized HTML and rewrites the opening tag. Folding also has to change the closing tag, which that approach would have to search for.

## Decisions

1. **An AST transformer builds the fold.** It replaces the blockquote node, so the container is balanced by construction and passes the sanitizer with the rest of the page. No sanitized HTML is rewritten.
2. **The sanitizer policy does not change.** The proposed ruling on the issue expected to add `details`, `summary` and `open`. bluemonday's `UGCPolicy` already admits all three, and the reader already styles a `<details>` an author writes by hand.
3. **Native `<details>`, no script.** Keyboard use, find-in-page and opening on a jump to a heading inside come from the browser. Live reload already keeps each `<details>` as the reader left it.
4. **The title follows the plain callout's rule.** Plain text becomes the title; a line with markup keeps the type's label and stays in the body. A test renders each shape both ways and compares them.
5. **The icon is skipped by the pan/zoom script by position.** The sanitizer drops `aria-hidden`, which that script uses to tell icons from diagrams. Admitting the attribute would widen the policy, so the script skips an SVG inside `summary.callout-title`.

6. **The body sits in a `<div>`.** Its end tag closes raw HTML an author left open in the body. Otherwise an unclosed `<details>` there would take the callout's own `</details>`, and the rest of the note would fold away.

## Risks / Trade-offs

- A stray `</details>` in the body ends the callout early, as a stray `</blockquote>` ends a plain one.
- Live reload keeps a callout as it is on screen, so changing its `-` to `+` while the page is open shows after a manual reload. Hand-written `<details>` behave the same way.

- Plain and foldable callouts are built in two places. The comparison test is what keeps them alike.
