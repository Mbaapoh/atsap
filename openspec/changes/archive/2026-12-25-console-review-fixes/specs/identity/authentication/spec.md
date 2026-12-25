## ADDED Requirements

### Requirement: Google sign-in returns the person to where they started

When a person starts Google sign-in from a console page, the console
SHALL return them to that page after a successful sign-in. It SHALL
accept only a local console path (starting with `/`, not `//`) and fall
back to the Overview otherwise, including when the browser cannot store
the path. A refused or cancelled Google sign-in SHALL be explained in
the console's own sign-in wording, with a way back to the sign-in page.

#### Scenario: The start page is restored
- **WHEN** a person is sent to sign in from /reports and completes Google sign-in
- **THEN** the console opens /reports

#### Scenario: A non-local return path is ignored
- **WHEN** the stored return path is `//evil.example`
- **THEN** the console opens the Overview

#### Scenario: A refused Google sign-in reads like the console
- **WHEN** Google sign-in completes but the platform refuses it (no linked person)
- **THEN** the callback shows the console's wrong-credentials wording and a link back to sign in
