## ADDED Requirements

### Requirement: A release carries the vendor's real verifying key

The one key a released artefact trusts SHALL be the vendor's real public
key, whose private key is held offline by the vendor and never on a
server or in CI. The release pipeline SHALL refuse to publish an
artefact whose trusted key is a placeholder, or that trusts any
development key. Tokens for released artefacts SHALL be signed only by
an offline vendor tool.

#### Scenario: A placeholder key blocks the release
- **WHEN** the release pipeline builds an artefact whose trusted key is the placeholder
- **THEN** the pipeline fails and nothing is published

#### Scenario: A development key blocks the release
- **WHEN** the release pipeline builds an artefact that trusts a development key
- **THEN** the pipeline fails and nothing is published

#### Scenario: A vendor-signed token activates a release
- **WHEN** a token signed with the vendor's private key for this installation is supplied to a released artefact
- **THEN** the installation is licensed with the token's capacity

#### Scenario: The vendor tool works offline
- **WHEN** the vendor signs a token
- **THEN** the tool reads the private key from a local file, makes no network request, and prints only the token
