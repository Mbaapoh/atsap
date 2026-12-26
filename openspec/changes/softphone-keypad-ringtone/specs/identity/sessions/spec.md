## ADDED Requirements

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
