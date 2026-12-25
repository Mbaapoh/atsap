## MODIFIED Requirements

### Requirement: The browser phone ends with the session or the tenant

When a person signs out, when their session ends, or when they switch
tenant, the console SHALL hang up any browser-phone call, unregister the
browser phone and forget its extension and SIP password. The phone SHALL
not reconnect in the new tenant until the person connects it again.
Before a sign-out or tenant switch that would end a browser-phone call
in progress, the console SHALL ask the person to confirm; declining
SHALL leave the call and the session as they were. A session that ends
on its own (expiry or withdrawal) SHALL end the call without asking.
When the page unloads (a reload, a close or a navigation away from the
console) during a browser-phone call, the console SHALL send the call's
BYE, CANCEL or rejection once, best effort and without asking, so the far
end is released.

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

#### Scenario: Reloading the page during a call releases the far end
- **WHEN** a person in a browser-phone call reloads or closes the page
- **THEN** the console sends the call's BYE before the page goes, and the far end leaves the call within three seconds

#### Scenario: A page unload with no call sends nothing
- **WHEN** a person with a registered browser phone and no call reloads the page
- **THEN** no call-ending message is sent

## ADDED Requirements

### Requirement: A browser-phone call in progress is visible on every page

While a browser-phone call is calling or established, the console SHALL
show, on every page except the phone page, an in-call region that names
the other party, shows how long the call has run, links back to the phone
page ("Return to call") and offers a Hang up button (Cancel while the call
is not yet answered). The region SHALL be a labelled landmark whose status
text is announced politely on a change of state, SHALL not take focus when
it appears, and SHALL be fully operable by keyboard. It SHALL disappear
when the call ends.

#### Scenario: A call stays visible after navigating away
- **WHEN** a person in a browser-phone call opens another page
- **THEN** the page shows who the call is with, its running duration, a Return to call link and a Hang up button

#### Scenario: Hanging up from another page ends the call
- **WHEN** a person in a call chooses Hang up in the in-call region on a page other than the phone page
- **THEN** the call ends, the far end is released and the region disappears

#### Scenario: The region is operable and announced
- **WHEN** a keyboard or screen-reader user has a call in progress and is on another page
- **THEN** the region is a labelled landmark, its status is read once on a state change without stealing focus, and Return to call and Hang up are reachable and activated by keyboard

#### Scenario: Nothing is shown without a call
- **WHEN** the browser phone is registered and idle, or not connected
- **THEN** no in-call region is shown
