# Coverage — softphone-call-presence (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), C console component,
B Playwright mocked, R Playwright on the rig, A UAT. Files marked *(new)* do
not exist today. Each console test ends with the axe scan (D-103). R needs
the dev rig and two Chromium contexts with fake media; it does not touch
the owner's baresip phones.

Scenario count: **9** (2 added + 1 modified-with-2 added on
identity/sessions, 1 modified requirement with 2 added scenarios on
endpoint-projection, 4 new on the indicator).

| Scenario | Tiers | Tests |
|---|---|---|
| Reloading the page during a call releases the far end | C, B, R | C `SoftphoneProvider ends a call on pagehide once` (fake client `endForUnload` called once) in `SoftphoneProvider.test.tsx`; B `browser-phone.spec.ts` "reload sends BYE" *(new; mocked signalling frame)*; R `browser-phone.rig.spec.ts` "reload mid-call releases the far end in 3 s" *(new)* |
| A page unload with no call sends nothing | C | C `pagehide with no call does nothing` and `listener removed on disconnect` |
| A call stays visible after navigating away | C, B, R | C `InCallIndicator shows who, duration, return link, hang up` *(new `InCallIndicator.test.tsx`)*; provider `answeredAt` transitions; B `shell.spec.ts` "in-call region on another page" (a11y scan on it); R `browser-phone.rig.spec.ts` "call visible from another page" |
| Hanging up from another page ends the call | C, R | C `Hang up calls hangup; Cancel while calling`; R as above (far end sees BYE) |
| The region is operable and announced | C, B | C role=region + accessible name, `role=status` text, no focus steal, keyboard activation of link and button; B axe scan with the region visible |
| Nothing is shown without a call | C | C `renders nothing when idle, not connected, or on /phone` |
| A browser that vanishes mid-call releases the far end | I, R | I `TestProjectExtension_MediaTimeoutOnBrowserEndpointsOnly` (rows hold 30/300; migration 0030 adds the columns) in `projector_integration_test.go`; U `mediaFor` WEBRTC values; R "offline then close, far end ends within timeout" *(slow, change end only)* |
| A stale media timeout is repaired | I | I `TestProjectExtension_ReportsAndRepairsStaleMediaTimeout` (clear the columns, `DiffExtension` reports `rtp_timeout`/`rtp_timeout_hold`, re-projection — what `Reconciler.Repair` does — repairs) in `projector_integration_test.go` |
| A SIP extension is unchanged (modified) | U, I | U `mediaFor` SIP has no timeout; I `TestProjectExtension_MediaTimeoutOnBrowserEndpointsOnly` asserts the SIP row's columns are null; `TestProjectExtension_SwitchToSIPClearsMediaTimeout` (a timeout on a SIP row is drift, re-projection clears it) |

## Gaps

- A real page death during a call cannot be proven in jsdom; B asserts the
  signalling frame, R proves the far end releases (design D4).
- Audio is not measured (UAT only). The engine's actual hang-up on RTP
  timeout is proven in R with real media loss, not by unit test; I proves
  only the projected rows.
- The front half (Asterisk honours `rtp_timeout` on a WebRTC leg when the
  browser is silent) is an assumption until task 2.3 runs; if it does not
  hold, the task stops and the design is revised.
