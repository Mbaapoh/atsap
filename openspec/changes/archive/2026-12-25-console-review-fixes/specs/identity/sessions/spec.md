## ADDED Requirements

### Requirement: The browser phone ends with the session or the tenant

When a person signs out, when their session ends, or when they switch
tenant, the console SHALL hang up any browser-phone call, unregister the
browser phone and forget its extension and SIP password. The phone SHALL
not reconnect in the new tenant until the person connects it again.
Before a sign-out or tenant switch that would end a browser-phone call
in progress, the console SHALL ask the person to confirm; declining
SHALL leave the call and the session as they were. A session that ends
on its own (expiry or withdrawal) SHALL end the call without asking.

#### Scenario: Signing out unregisters the phone
- **WHEN** a person with a registered browser phone and no call signs out
- **THEN** the phone unregisters and the next person to sign in in that browser sees it disconnected

#### Scenario: Switching tenant disconnects the phone
- **WHEN** a person with a registered browser phone in tenant A switches to tenant B
- **THEN** the phone is disconnected, shows no extension from tenant A, and does not reconnect until connected again

#### Scenario: Leaving during a call is confirmed
- **WHEN** a person in a browser-phone call chooses Sign out or switches tenant
- **THEN** the console asks to confirm ending the call; declining keeps the call and the session

#### Scenario: An expired session ends the phone
- **WHEN** the session expires while the browser phone is registered
- **THEN** the phone unregisters without asking
