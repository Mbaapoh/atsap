# Tasks — softphone-keypad-ringtone

Shift-left cadence (D-93, `docs/TESTING.md` §8): one task is one commit,
tests written red first by `qa-engineer`, `implementer`, then
`code-reviewer`. Tiers: U unit, I integration (`atsapbx_test`), C console
component, B Playwright mocked, R Playwright on the rig, A UAT. Test plan:
`coverage.md`. Every console test runs the axe scan (D-103). R uses two
Playwright browsers with fake media devices, never the owner's phones.

## 0. Test plan

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed; every delta scenario mapped to tiers and named tests (qa-engineer, product-owner); OQ-1..OQ-3 answered by the owner

## 1. Slice: DTMF keypad

- [x] 1.1 Client: `Softphone.sendDigits` and `SipSoftphone.sendDigits` (established only, `[0-9*#]`, via `sendDtmf`, returns false not throw); unit tests with a fake session description handler — C
- [x] 1.2 Provider: `sendDigits` and a per-call `digits` list cleared on end; fake clients updated — C
- [x] 1.3 `Keypad` on /phone: labelled group, 12 native buttons, in-group keyboard entry, repeat ignored, quiet readout, shown only in-call; "Keypad" reachable via the region's Return to call link (no change if text stays) — C, B (mocked, a11y scan)
- [ ] 1.4 R: browser A calls the rig IVR flow number (menu seeded as in `flows.rig.spec.ts`), presses 1 on the keypad, extension B's browser rings; asserts the digit on the wire via Asterisk `ChannelDtmfReceived` or the routed result — R

## 2. Slice: DTMF contract in the engine

- [x] 2.1 Verify the realtime `ps_endpoints.dtmf_mode` column exists (add a migration in this task only if not) — I
- [x] 2.2 Projector: `dtmfMode` `rfc4733` for WEBRTC, none for SIP, in the upsert, the drift query and compare; stale value reported and repaired — U (`mediaFor`), I (`atsapbx_test`)

## 3. Slice: ringtone

- [x] 3.1 `ringtone.ts`: synthesis over an injectable `AudioContext`, cadence scheduling, `start/stop/unlock/setMuted`, never throws with no or suspended context — C (fake context)
- [x] 3.2 Provider: ring on `incoming`, stop on any other state and unmount; one-shot first-gesture unlock listener; mute preference in `localStorage` (try/catch) — C
- [x] 3.3 /phone "Mute ringtone" checkbox; remembered across reload; axe scan — C, B
- [ ] 3.4 R: with a first gesture done, an invitation starts the audio graph and answering stops it (assert via an `AudioContext` spy, not by hearing) — R

## 4. Change end

- [ ] 4.1 Full Go I on `atsapbx_test`, `make console-check`, `make quality`, `make coverage-ratchet`, rig R tier, UAT; `docs/uat/browser-calling.md` steps for keypad and ringtone (owner ears); PROGRESS gap closed; `make docs`, `openspec validate softphone-keypad-ringtone --strict` and `--specs --strict` — A
