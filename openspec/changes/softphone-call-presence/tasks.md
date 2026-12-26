# Tasks — softphone-call-presence

Shift-left cadence (D-93, `docs/TESTING.md` §8): one task is one commit,
tests written red first by `qa-engineer`, `implementer`, then
`code-reviewer`. Tiers: U unit, I integration (`atsapbx_test`), C console
component, B Playwright mocked, R Playwright on the rig, A UAT. Test plan:
`coverage.md`. Every console test runs the axe scan (D-103). R tests use
two Playwright browsers with fake media devices, never the owner's phones.

## 0. Test plan

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed; every delta scenario mapped to tiers and named tests (qa-engineer, product-owner); OQ-1 and OQ-2 answered by the owner

## 1. Slice: a call is visible and endable from every page

- [x] 1.1 Provider: `answeredAt` in `SoftphoneApi`, set on first `in-call`, cleared on idle/ended; unit tests of the transitions — C
- [x] 1.2 `InCallIndicator` in the shell (`phoneCall` slot in `AppShell`, wired in `routes.tsx`): who, ticking duration, Return to call, Hang up/Cancel, region + polite status, no focus steal, hidden on /phone and with no call — C, B (mocked, a11y scan)
- [ ] 1.3 R: on the rig, two browsers call, A navigates to another page, sees the region, B sees the call; A hangs up from the region and B's call ends — R

## 2. Slice: a vanished page does not leave the far end up

- [ ] 2.1 Client: `SipSoftphone.endForUnload()` and the provider's `pagehide` listener (only in a call, once, removed on disconnect) — C, B (mocked signalling asserts the BYE/CANCEL frame on reload)
- [ ] 2.2 Engine: projector sets `rtp_timeout` and `rtp_timeout_hold` on WEBRTC endpoints (values per OQ-1), included in the drift check and repair; SIP endpoints unchanged — U, I (`atsapbx_test`)
- [ ] 2.3 R: reload mid-call, B's call ends in under 3 s; offline-then-close, B's call ends within the timeout plus margin — R

## 3. Change end

- [ ] 3.1 Full Go I on `atsapbx_test`, `make console-check`, `make quality`, `make coverage-ratchet`, rig R tier, UAT; `docs/uat` step added; PROGRESS gap F-B closed; `make docs`, `openspec validate softphone-call-presence --strict` and `--specs --strict` — A
