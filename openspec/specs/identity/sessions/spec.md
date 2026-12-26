# identity/sessions Specification

## Purpose
Establishes how a person stays signed in to the console: a session that outlives the short-lived access token, can be withdrawn at any moment, detects a stolen refresh secret, and lets a person who belongs to several tenants move between them without ever holding authority over more than one at a time.

## Requirements

### Requirement: Signing in starts a session

A successful password sign-in SHALL start a session and return:
- an access token naming one membership;
- the memberships the person may choose between;
- a refresh secret, delivered only in a cookie that page scripts cannot read and that the browser sends only to same-site requests.

The refresh secret SHALL be stored only as a one-way digest.

#### Scenario: A person with one tenant is signed straight in

- **WHEN** a person who is a member of exactly one tenant signs in
- **THEN** the access token names that membership and the refresh secret is set in an HttpOnly, SameSite=Strict cookie

#### Scenario: A person with several tenants chooses one

- **WHEN** a person who is a member of several tenants signs in
- **THEN** the response lists those memberships, and choosing one issues an access token for that tenant only

#### Scenario: The refresh secret cannot be read back

- **WHEN** a session's stored record is inspected directly in the database
- **THEN** the refresh secret is not present and cannot be derived from what is stored

### Requirement: Refreshing rotates the secret and detects reuse

Refreshing a session SHALL issue a new access token and a new refresh secret, and the previous secret SHALL stop working, except that it is accepted once more as a retry during a grace window. If the immediately previous secret is presented within 30 seconds of being rotated away — the response that carried its replacement having been lost — the system SHALL treat the request as a retry: it SHALL rotate again, issuing a new access token and refresh secret, and the secret whose response was lost SHALL stop working. The window SHALL be measured from the original rotation, and retries SHALL NOT extend it. Each retry SHALL be recorded as an authentication event. If a rotated secret is presented after the window has closed, the system SHALL revoke the whole session, because only a copy can present it.

#### Scenario: Refresh keeps a person signed in

- **WHEN** a person refreshes their session before it expires
- **THEN** they receive a new access token and a new refresh secret, and the previous secret works only as a retry within the grace window

#### Scenario: A refresh whose response was lost is retried

- **WHEN** a session is refreshed, the response never reaches the browser, and the browser refreshes again with the previous secret within 30 seconds
- **THEN** the refresh succeeds with a new access token and a new refresh secret, the session is not revoked, the secret issued in the lost response no longer works, and the retry is recorded as an authentication event

#### Scenario: Retries do not extend the window

- **WHEN** the previous secret is presented again more than 30 seconds after it was first rotated away, even though it was accepted as a retry within the window
- **THEN** the request is refused and the session is revoked

#### Scenario: A replayed secret revokes the session

- **WHEN** a refresh secret that was rotated away more than 30 seconds ago is presented
- **THEN** the request is refused, the session is revoked, and the current secret and every access token of that session stop working on their next use

#### Scenario: An older or unknown secret is refused

- **WHEN** a secret is presented that is neither the session's current secret nor its immediately previous one
- **THEN** the request is refused as unauthenticated and the session is unchanged

### Requirement: Switching tenant never widens a token

A person SHALL change the tenant they act in by refreshing their session for another of their memberships. Each access token SHALL name exactly one membership, and a refresh SHALL refuse a tenant the person is not an active member of.

#### Scenario: Switching to another tenant

- **WHEN** a person refreshes their session naming another tenant they belong to
- **THEN** the new access token names that tenant's membership, and requests naming the previous tenant are refused with it

#### Scenario: Switching to a tenant the person does not belong to

- **WHEN** a person refreshes naming a tenant where they have no active membership
- **THEN** the refresh is refused, and the response is the same whether or not that tenant exists

### Requirement: Sessions expire when idle and absolutely

A session SHALL expire 30 minutes after its last refresh, and SHALL expire 12 hours after it began whatever its activity. An expired session SHALL NOT be refreshed.

#### Scenario: An idle session expires

- **WHEN** a session is not refreshed for more than 30 minutes
- **THEN** refreshing it is refused, and the person must sign in again

#### Scenario: An active session still ends at 12 hours

- **WHEN** a session has been refreshed continually for 12 hours
- **THEN** the next refresh is refused, and the person must sign in again

### Requirement: Ending a session takes effect on the next request

Signing out, a password change or reset, a replayed refresh secret, and disabling the person's account SHALL each end the affected sessions. Every access token issued from an ended session SHALL be refused on its next use, without waiting for it to expire.

#### Scenario: Signing out ends access at once

- **WHEN** a person signs out and their access token is then presented
- **THEN** it is refused as unauthenticated, although it has not yet expired, and the refresh cookie is cleared

#### Scenario: Disabling an account ends its sessions

- **WHEN** a platform operator disables a person's account while they are signed in
- **THEN** their next request is refused, and their session cannot be refreshed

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

### Requirement: The browser phone has an in-call keypad

While a browser-phone call is established, the phone page SHALL show a
keypad: a labelled group of twelve buttons (0 to 9, star and pound).
Activating a button, by pointer or keyboard, or pressing the matching key
while focus is inside the keypad, SHALL send that digit to the far end as
RFC 4733 DTMF in the call's media. The keypad SHALL be absent when no call
is established, SHALL NOT announce anything per key beyond the button's own
activation, and SHALL show the digits sent so far for the current call.

#### Scenario: A pressed key sends one DTMF digit
- **WHEN** a person in an established browser-phone call presses the 5 button
- **THEN** one DTMF digit 5 is sent in the call's media and the digits sent show "5"

#### Scenario: A key typed in the keypad presses its button
- **WHEN** focus is on a keypad button and the person types 7, star or pound
- **THEN** the matching digit is sent once, and holding the key sends it once

#### Scenario: Keys elsewhere on the page send nothing
- **WHEN** a person types digits in the number field or outside the keypad during a call
- **THEN** no DTMF is sent

#### Scenario: Digits reach an IVR menu
- **WHEN** a person on a browser-phone call to an IVR menu presses 1 on the keypad
- **THEN** the menu routes the call as for digit 1

#### Scenario: No keypad without an established call
- **WHEN** the browser phone is idle, calling, ringing or ended
- **THEN** no keypad is shown

#### Scenario: The keypad is labelled and quiet
- **WHEN** a screen-reader user reaches the keypad during a call
- **THEN** it is a labelled group of native buttons reachable in tab order, and pressing a key causes no live announcement beyond the button's activation

### Requirement: An incoming browser-phone call rings

While a browser-phone call is incoming, the console SHALL play a ringtone
generated in the browser, and SHALL stop it when the call is answered,
rejected, cancelled or ended. The person SHALL be able to mute the
ringtone with a preference the console remembers in that browser. The
console SHALL start audio only after the person's first interaction with the
page, SHALL never block or fail a call because audio is unavailable or not
yet allowed, and SHALL keep the visual incoming-call cue in every case.

#### Scenario: An incoming call rings
- **WHEN** an invitation arrives for a registered browser phone and the person has already interacted with the page
- **THEN** a ringtone plays until the call is answered, rejected, cancelled or ended

#### Scenario: A muted ringtone is silent
- **WHEN** the person has chosen Mute ringtone and an invitation arrives
- **THEN** no ringtone plays and the incoming-call cue is shown

#### Scenario: The mute preference is remembered
- **WHEN** the person mutes the ringtone and reloads the page
- **THEN** the preference is still muted

#### Scenario: Audio not yet allowed never breaks the call
- **WHEN** an invitation arrives before the browser has allowed audio, or audio is unavailable
- **THEN** no ringtone plays, nothing is thrown, and the call can still be answered or rejected

#### Scenario: Ringing stops with the call
- **WHEN** a ringing call is answered, rejected or cancelled by the caller
- **THEN** the ringtone stops at once
