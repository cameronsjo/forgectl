## ADDED Requirements

### Requirement: Desk web page sign-out
The `desk serve` page SHALL offer to sign out. Signing out MUST make the server refuse that session's cookie from then on, for reads and writes, after a restart too, and MUST leave other browsers' sessions alone. The record of it MUST NOT hold the cookie. When the record cannot be read, the server SHALL refuse every session. When it cannot be written, the sign-out SHALL fail with an error.

#### Scenario: Copied cookie
- **WHEN** a browser signs out and its old cookie is sent again
- **THEN** the server answers 401

#### Scenario: Forged sign-out
- **WHEN** a POST to `/sign-out` carries a wrong CSRF token
- **THEN** it is refused with 403 and the session stays valid

### Requirement: Desk web page shows a look-alike host
A link that shows its own URL, in an ask's links or its steps, SHALL show the host's ASCII (punycode) form beside it when the two differ. A host with no safe ASCII form SHALL be marked as unsafe.

#### Scenario: Unlabelled Unicode host
- **WHEN** an ask links `https://іthub.com/x`, spelled with a Cyrillic letter, with no label
- **THEN** the page shows the host's `xn--` name beside the link

### Requirement: Desk ui follows a replaced asks log
When the asks log is gone, another file, or shorter than what `desk ui` has read, `desk ui` SHALL drop what it read and show the log that is there now.

#### Scenario: Log moved aside
- **WHEN** the operator moves `asks/log.jsonl` aside while `desk ui` is open, and a new ask is recorded
- **THEN** `desk ui` shows only the new ask
