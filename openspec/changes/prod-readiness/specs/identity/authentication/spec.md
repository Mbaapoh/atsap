## MODIFIED Requirements

### Requirement: Failed authentication attempts are visible
Every failed authentication or token validation SHALL produce a warning-level
log entry identifying what was attempted and the client address the platform
resolved for the request (through its trusted proxies), and SHALL NOT include
the presented password, key, secret or token in that entry. Every failed
password sign-in SHALL additionally be recorded in the person's authentication
history, or without a person when the email has no account.

#### Scenario: Failed login is logged without the credential
- **WHEN** authentication fails because of a wrong password
- **THEN** a warning-level entry records the attempt, a history entry records
  it against the person, and the attempted password appears in neither

#### Scenario: Failed login names the client address
- **WHEN** authentication fails for a request that reached the platform through a trusted proxy
- **THEN** the warning-level entry carries the original client address, not the proxy's

#### Scenario: An untrusted forwarding header is ignored
- **WHEN** a request from an address that is not a trusted proxy carries a forwarding header naming another address
- **THEN** the entry carries the connecting address, not the one in the header
