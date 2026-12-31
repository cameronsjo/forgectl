## ADDED Requirements

### Requirement: Search route
`docs serve` SHALL answer `GET /api/search?q=` with at most 30 full-text hits as `{"query","results","truncated","partial"}`, each result carrying `root`, `path`, `title`, `line`, `snippet`, the `heading` slug it sits under and an `href`. It MUST use ripgrep, pass every hit through the docs index, and read no parameter but `q`.

#### Scenario: Hit under a heading
- **WHEN** the reader's page searches for text that follows `## Step One`
- **THEN** the hit's `heading` is `step-one` and its `href` ends in `#step-one`

#### Scenario: Doc outside the root
- **WHEN** a symlink in the root points at a matching file outside it
- **THEN** no hit names that file

### Requirement: Search route answers
`truncated` SHALL be true when more hits may exist, including in a doc that returned five. An invalid query is 400 and MUST NOT start a process. Hits come from the markdown source, so they can include text the page hides.

#### Scenario: Line break in the query
- **WHEN** the query holds a line break
- **THEN** the answer is 400 and no search runs

### Requirement: Search route limits
The search route SHALL run at most two searches at once, each under a five second deadline, and answer 429 when no slot frees within a second. Besides the checks every route has, it MUST answer 403 when the `X-Forgectl-Search` header is absent, `Sec-Fetch-Site` is present and not `same-origin` or `none`, or `Sec-Fetch-Dest` is present and not `empty`. A response MUST NOT contain an absolute path or a backend's error text.

#### Scenario: Image in a document
- **WHEN** a doc holds `![x](/api/search?q=word)` and a browser opens it
- **THEN** the request is answered 403 and no search runs

#### Scenario: Another local port
- **WHEN** a page on another localhost port requests the route
- **THEN** the request is answered 403 and no search runs

### Requirement: Search pane
The reader's sidebar box SHALL list text matches above the doc tree, linked to their headings, and `/` SHALL focus it when no text field has focus. Hit text MUST be shown as text, never as markup.

#### Scenario: Open a hit
- **WHEN** the operator types a word and clicks a match
- **THEN** the doc opens at the heading above the match
