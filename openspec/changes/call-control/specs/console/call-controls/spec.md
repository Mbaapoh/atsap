## ADDED Requirements

### Requirement: In-call controls follow the call's server state

The console SHALL show in-call controls for the signed-in person's live call on the browser phone and in the call session bar. It SHALL derive every control and label from the server's live-call state, not from local assumptions. A connected two-party call SHALL offer Hold, Transfer, Add person, Mute, Keypad and Hang up. A call the person has put on hold SHALL offer Resume and a running hold timer. A call held from the desk phone SHALL say so and SHALL NOT offer Resume. Every control action SHALL go through the public API. The browser phone SHALL never send its own SIP hold or transfer.

#### Scenario: Hold and resume from the browser phone
- **WHEN** a person on a browser-phone call clicks Hold, then Resume
- **THEN** the hold and resume requests are sent through the API, the button reads Resume with a running "On hold" timer while held, and it returns to Hold once the server reports the party Connected

#### Scenario: A desk-phone hold is shown without Resume
- **WHEN** the server reports the call held from the desk phone
- **THEN** the controls show "On hold from the phone" and no Resume button

#### Scenario: The browser phone never sends a SIP hold
- **WHEN** a person holds a browser-phone call
- **THEN** no SIP re-INVITE to hold is sent by the browser

### Requirement: The transfer dialog shows who is available and offers both kinds of transfer

The console SHALL open a transfer dialog with one search box for a name or number. It SHALL list colleagues, queues and call flows, with each colleague's availability shown as a text label and an icon, never colour alone, refreshed while the dialog is open. It SHALL offer a typed number as a destination. It SHALL offer "Transfer now" (blind) and "Talk first" (announced). "Talk first" SHALL be disabled for queues, call flows and voicemail, with the reason shown. Each colleague SHALL also offer "Voicemail". Add person SHALL use the same dialog with a single "Add to call" action.

#### Scenario: Pick an available colleague and transfer now
- **WHEN** a person opens Transfer, types "mar", and chooses "Transfer now" on Maria, who is listed "Available"
- **THEN** a blind transfer to Maria's extension is requested, and the call ends for the person with "Transferred to Maria"

#### Scenario: Availability changes while the dialog is open
- **WHEN** Maria answers another call while the dialog is open
- **THEN** her row shows "On a call" within 3 seconds

#### Scenario: Talk first is not offered for a queue
- **WHEN** a person selects a queue in the dialog
- **THEN** "Talk first" is disabled, and the dialog says that queues, menus and voicemail take a blind transfer

#### Scenario: Transfer to a typed external number
- **WHEN** a person types an external number and chooses "Transfer now"
- **THEN** a blind transfer to that number is requested

### Requirement: The consultation panel drives an announced transfer

During an announced transfer, the console SHALL show who is on hold and who is being called or talked to. While the target rings, it SHALL offer Cancel and "Transfer now". Once the target answers, it SHALL offer Swap, Complete transfer and Cancel. It SHALL follow the server's state when the target refuses, does not answer or hangs up, and when the caller hangs up.

#### Scenario: Consult, swap and complete
- **WHEN** a person chooses "Talk first" on Maria, Maria answers, the person swaps twice and then completes
- **THEN** the panel shows "Caller on hold · talking to Maria", then the caller, then Maria, and after completion the call ends for the person with "Transferred to Maria"

#### Scenario: The target does not answer
- **WHEN** Maria does not answer the consultation
- **THEN** the panel closes, and the controls show the person talking to the caller again, with "Maria didn't answer. You're back with your caller."

#### Scenario: The caller hangs up during the consultation
- **WHEN** the caller hangs up while the person talks to Maria
- **THEN** the panel shows "The caller hung up. You're still talking to Maria." and offers Hang up

### Requirement: The conference list shows every party and lets the person remove one

During a call with three live parties, the console SHALL list every party with their name or number and state. It SHALL offer Remove for every party other than the person. It SHALL hide Hold and Transfer, and SHALL show a party being added as "Calling…" with Cancel.

#### Scenario: Add a third party and remove them
- **WHEN** a person adds Maria, Maria answers, and the person chooses Remove on Maria
- **THEN** the list shows three parties after Maria answers, and two after the removal, with Hold available again

#### Scenario: A full conference
- **WHEN** a call already has the maximum number of parties
- **THEN** Add person is disabled with "This call already has the maximum number of people."

### Requirement: Call-control refusals are shown in place and success only when real

The console SHALL show a refused control action's server text inside the dialog or panel that made the request, announced as an alert. It SHALL show a change as done only once the server's state reports it. After an aborted or precondition refusal, it SHALL refresh the call.

#### Scenario: A refused external transfer
- **WHEN** a transfer to an external number is refused by the person's outbound class
- **THEN** the dialog shows "You can't transfer to that number." as an alert and stays open, and the call controls are unchanged

#### Scenario: The engine is unavailable
- **WHEN** a hold is refused as unavailable
- **THEN** the controls show "Calls can't be changed right now. Your call is unaffected." and still show the call as connected

### Requirement: Call controls are accessible and follow permissions

Every call control SHALL be operable by keyboard alone and SHALL have an accessible name that says what it does. State changes SHALL be announced in a polite live region ("Call on hold", "Calling Maria", "Transferred to Maria", "Maria joined"). The target list SHALL follow the combobox and listbox pattern. Focus SHALL return to the control that opened a dialog when it closes. The screens SHALL pass the WCAG 2.2 A/AA scan in every browser and rig test. A control the person's roles do not permit SHALL NOT be shown.

#### Scenario: Transfer by keyboard only
- **WHEN** a person tabs to Transfer, presses Enter, types a name, picks a colleague with the arrow keys and presses Enter on "Transfer now"
- **THEN** the transfer is requested, the outcome is announced, and focus returns to the controls

#### Scenario: State changes are announced
- **WHEN** a call goes on hold
- **THEN** the live region announces "Call on hold"

#### Scenario: No permission, no control
- **WHEN** a person whose roles do not grant `call.control` is on a call
- **THEN** Hold, Transfer and Add person are not shown
