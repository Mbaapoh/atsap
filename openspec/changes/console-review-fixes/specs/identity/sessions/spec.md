## ADDED Requirements

### Requirement: The browser phone ends with the session or the tenant

When a person signs out, when their session ends, or when they switch
tenant, the console SHALL hang up any browser-phone call, unregister the
browser phone and forget its extension and SIP password. The phone SHALL
not reconnect in the new tenant without being connected again.

#### Scenario: Signing out unregisters the phone
- **WHEN** a person with a registered browser phone signs out
- **THEN** the phone unregisters and the next person to sign in in that browser sees it disconnected

#### Scenario: Switching tenant disconnects the phone
- **WHEN** a person with a registered browser phone in tenant A switches to tenant B
- **THEN** the phone is disconnected and shows no extension from tenant A
