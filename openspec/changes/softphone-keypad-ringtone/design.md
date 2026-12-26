# Design — softphone-keypad-ringtone

D-80, D-81, D-84 and HLD-19 §6 stand (SIP.js over WS, provider above the
route tree, installation STUN/TURN).

## Facts found

- `SipSoftphone` (`client.ts`) has no DTMF. SIP.js's web
  `SessionDescriptionHandler.sendDtmf(tones, {duration, interToneGap})`
  uses `RTCDTMFSender.insertDTMF` on the first sender: RFC 4733
  telephone-event in RTP, not SIP INFO (the lib's `session.info()` is the
  INFO path and is not used). The offer must carry `telephone-event`; the
  WebRTC SDP from browsers does, and Asterisk answers it.
- The projector (`mediaFor`, `api/internal/pbx/acl/asterisk/projector.go`)
  writes no `dtmf_mode`, and `core/` and the migrations set none, so the
  endpoint takes Asterisk's default, `rfc4733`. It works today; pinning is
  for contract and drift (as D3 of softphone-call-presence).
- The IVR reads digits on the engine side (`ChannelDtmfReceived`, D-90), so
  RFC 4733 reaching the channel is what the menu needs.
- `PhonePage` `Connected` renders Mute and Hang up in a `role="status"`
  block while calling/in-call; `SoftphoneApi` has `muted`, `toggleMute`.
- `PhoneIndicator` is the top-bar "Incoming call" cue; answer and reject
  stay on /phone (call-presence D1). The incoming state is `call ===
  "incoming"`.

## D1. DTMF path

`Softphone` gains `sendDigits(digits: string): boolean`. `SipSoftphone`
implements it only for an established session, validating `^[0-9*#]+$`
(and sending one digit per press), via the session's
`sessionDescriptionHandler.sendDtmf(digit, {duration: 100, interToneGap:
70})`; it returns false (never throws) with no session, a non-established
session or a failed send. `SoftphoneApi.sendDigits` forwards it and
appends to a per-call `digits` list (cleared when the call ends), so the
readout survives navigation to the shell and back. Fakes in tests
implement it; no engine needed for C.

## D2. Keypad component and accessibility

`Keypad` renders `<div role="group" aria-label="Keypad">` of twelve native
`<button type="button">` elements in a 3x4 grid, accessible names "1" ..
"9", "star", "0", "pound" (visible text 1..9, *, 0, #). Targets are 44 px.
Keyboard: Tab reaches each button; Enter/Space press natively. While focus
is inside the group, a printable key 0-9, `*` or `#` presses the matching
button (a `keydown` handler on the group, not the document, so typing in
the number field or elsewhere is never hijacked); repeats
(`event.repeat`) are ignored. No `aria-pressed` is used. The "Digits sent" readout is a plain element
referenced by `aria-describedby` of the group, not `aria-live`, so nothing
is announced per key except the button's own activation; it caps at 32
digits visible. The keypad is rendered only while `call === "in-call"`
(DTMF before answer has nowhere to go) and its buttons are disabled when
`sendDigits` returns false. axe scan (D-103) on the page with the keypad.

## D3. Ringtone

`ringtone.ts` exports `createRingtone(): { start(): void; stop(): void;
unlock(): void; setMuted(m: boolean): void }` over an injected
`AudioContext` factory (default `window.AudioContext`), so C tests use a
fake context. Sound: a two-oscillator (440 Hz + 480 Hz) cadence of 1 s on
and 3 s off via `GainNode` scheduling on the context clock (gain ramps of
20 ms to avoid clicks, peak gain 0.15), repeated by scheduling the next
cycle ahead; no `setInterval` beyond a short refill timer. `stop()` ramps
to zero, stops and disconnects the oscillators.

Autoplay: `SoftphoneProvider` calls `unlock()` from a one-shot capture
listener on `pointerdown` and `keydown` on `window` (added at mount,
removed after the first gesture). `unlock()` creates the context if
absent and calls `resume()`, swallowing any rejection. `start()` with a
context that is not `running` does nothing and never throws; if the
gesture arrives while a call is already ringing the ring starts then.
Registering the phone (the Connect click) is itself a gesture, so in
normal use the context is already running when a call arrives.

Lifecycle: the provider starts the ring when `call` becomes `incoming`
and stops it on any other value and on unmount/disconnect. The ring does
not run when muted or in a call already (a second invitation is rejected
by the client).

## D4. Mute preference and the region

Preference key `atsap.phone.ringtoneMuted` in `localStorage` (try/catch;
absent storage means unmuted and is not persisted). A checkbox "Mute
ringtone" on /phone (Registered view) toggles it; `setMuted` takes effect
immediately and stops a ring in progress. No server state. The shell
`InCallIndicator` (which already links to /phone) shows its link text as
"Return to call" unchanged; the keypad is reached through that link, so
no in-shell keypad is built (cheap-and-scoped per the brief).

## D5. Engine pin

`projectedMedia` gains `dtmfMode`: `"rfc4733"` for WEBRTC, empty for SIP
(left null, SIP endpoints unchanged). It is written by the upsert, read
back in the drift query and compared by `expectString` like the other
fields. Needs the `ps_endpoints.dtmf_mode` column; Asterisk's realtime
schema has it, so no migration is expected (task 2.2 verifies; if the
column is missing a migration is added in that task, as migration 0030 was
for rtp_timeout).

## D6. Proof

C proves the UI against a fake client and fake `AudioContext`; U proves
`mediaFor`; I proves the rows; R proves the real wire: browser A calls an
IVR flow's number, presses 1 on the keypad and B (the target extension)
rings. A bundled-keypad test cannot prove the ring sounds (UAT, owner ears).
