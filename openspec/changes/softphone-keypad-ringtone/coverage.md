# Coverage — softphone-keypad-ringtone (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), C console
component, B Playwright mocked, R Playwright on the rig, A UAT. Files
marked *(new)* do not exist today. Each console test ends with the axe scan
(D-103). R uses two Chromium contexts with fake media; it does not touch
the owner's phones.

Scenario count: **15** (11 identity/sessions, 4 endpoint-projection incl.
2 added).

| Scenario | Tiers | Tests |
|---|---|---|
| A pressed key sends one DTMF digit | C, B | C `Keypad press calls sendDigits("5") once`, `SipSoftphone.sendDigits uses sendDtmf` (fake SDH) *(new `Keypad.test.tsx`, `client` test)*; B `browser-phone.spec.ts` "keypad press" |
| A key typed in the keypad presses its button | C | C `typing 7 * # in the group sends once; repeat ignored` |
| Keys elsewhere on the page send nothing | C | C `typing in the number field sends nothing` |
| Digits reach an IVR menu | R | R `browser-phone.rig.spec.ts` "keypad digit routes an IVR menu" *(new)* |
| No keypad without an established call | C | C `no keypad idle, calling, incoming, ended` |
| The keypad is labelled and quiet | C, B | C group role + name, no `aria-live` in the keypad subtree; B axe scan with keypad |
| An incoming call rings | C, R | C `ring starts on incoming after unlock, stops on other states` (fake AudioContext); R "invitation starts the audio graph" *(new)* |
| A muted ringtone is silent | C | C `muted: start() creates no oscillator` |
| The mute preference is remembered | C, B | C `localStorage round trip, storage throwing`; B reload keeps the checkbox |
| Audio not yet allowed never breaks the call | C | C `suspended context or no AudioContext: no throw, answer still works` |
| Ringing stops with the call | C | C `answer/reject/ended stop the ring` |
| A WEBRTC endpoint uses RFC 4733 DTMF | U, I | U `mediaFor` WEBRTC `dtmfMode`; I `TestProjectExtension_DtmfModeOnBrowserEndpointsOnly` |
| A stale DTMF mode is repaired | I | I `TestProjectExtension_ReportsAndRepairsStaleDtmfMode` |
| A SIP extension is unchanged (modified) | U, I | U `mediaFor` SIP has no `dtmfMode`; I SIP row column null |

## Gaps

- The sound itself is not measurable in CI: R asserts the audio graph via a
  spy, A (owner ears) confirms pleasantness and volume.
- The first-gesture policy is browser-specific; Chromium is tested, Firefox
  and Safari are UAT only.
- RFC 4733 detection on the engine is proven by the IVR route in 1.4; it
  assumes the IVR flow seeding of `flows.rig.spec.ts`.
