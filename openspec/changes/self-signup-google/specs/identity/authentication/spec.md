## MODIFIED Requirements

### Requirement: Google never creates a person

The system SHALL find a person by the provider's issuer and stable
subject only. It SHALL NOT create a person or a membership from a Google
**sign-in**, and SHALL refuse an account with no link exactly as a wrong
password is refused. Only the separate self sign-up path (capability
`identity/self-signup`, D-111) MAY create a person and a membership from
Google, and only when sign-up is switched on, the email is verified, and
neither the Google account nor the email belongs to anyone. A sign-in
callback SHALL never be treated as a sign-up.

#### Scenario: A linked person signs in
- **WHEN** a person linked to Google completes the callback with a valid, verified ID token
- **THEN** the system starts that person's session

#### Scenario: An unlinked Google account is refused
- **WHEN** a Google account with no link completes the sign-in callback
- **THEN** the system refuses with the same answer as a wrong password and creates nothing

#### Scenario: Sign-in does not turn into sign-up
- **WHEN** self sign-up is switched on and an unknown Google account completes a callback whose request was started as a sign-in
- **THEN** the system refuses it as an unlinked account and creates nothing
