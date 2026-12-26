# Design — softphone-call-presence

Decisions D-80, D-81 and D-84 and HLD-19 §6 stand (SIP.js over WS,
provider above the route tree, installation STUN/TURN). Nothing here
reopens them.

## Facts found

- `SoftphoneProvider` lives above the route tree (D-81), so call state
  (`call`, `remote`, `number`) is available to any shell component.
  `callInProgress()` already means calling, incoming or in-call.
- `SipSoftphone.hangup()` sends BYE (established), CANCEL (calling) or
  reject (invitation). Only the UI paths call it; nothing hooks page
  unload. `disconnect()` also unregisters.
- `PhoneIndicator` shows a text label only. `CallSessionBar` is the
  separate click-to-call (API-placed) call panel, mounted by the shell as
  `callBar`; it is not the browser phone and is not reused for it.
- The engine: `pjsip.conf` defines no `rtp_timeout`, and the projector
  (`api/internal/pbx/acl/asterisk/projector.go`, `mediaFor`) writes none, so
  Asterisk's default applies: `rtp_timeout = 0` (disabled), and no session
  timers are configured. Asterisk does not drop a call on loss of ICE
  consent. A vanished WebRTC leg therefore stays up until the far end hangs
  up. The "more than 10 s" in F-B is not a bounded delay; it is open ended.
  So the hang is partly server-side and the engine change is needed.

## D1. Placement: a shell region, not a page banner

`InCallIndicator` is mounted by `AppShell` beside `callBar` (new slot
`phoneCall`), rendered only while `call` is `calling` or `in-call` and the
route is not /phone. An incoming call keeps its existing cue (top bar,
"Incoming call"); answer and reject stay on /phone. This keeps one owner
per concern and avoids a second ringing UI.

Content: "In call with {remote}" (or "Calling {remote}"), a duration that
ticks each second from the moment the call became `in-call`, a link
"Return to call" (/phone) and a button "Hang up" (`hangup()`; "Cancel"
while `calling`, as `CallSessionBar` does).

The provider gains `answeredAt: number | null`, set on the first `in-call`
event and cleared on `idle` or `ended`, so the timer survives navigation.

## D2. Accessibility

`<section role="region" aria-label="Browser phone call">` containing a
visually present text status in a `role="status"` element (polite). The
status text changes only on state change, not every second; the ticking
duration is `aria-hidden` and carries a `<time>` with a coarse accessible
text refreshed each minute, so a screen reader is not interrupted every
second. Link and button are native elements, reachable in tab order,
focus-visible, with 44 px targets. The a11y scan (D-103) runs on every B
and R test that ends on a page showing it. The region does not take focus
when it appears (an incoming call never steals focus mid-typing); it is
announced politely.

## D3. Ending the call on unload

Client: `SipSoftphone.endForUnload()` sends the same BYE / CANCEL / reject
as `hangup()` but does not await the transaction and does not touch React
state. `SoftphoneProvider` registers one `pagehide` listener
(`{ capture: true }`) for as long as a connection is held, calling the
client's `endForUnload()` when `callInProgress(call)`. `beforeunload` is
not used (it runs even when the person cancels the leave, and would end a
call that carries on).

Best effort: a WebSocket send during `pagehide` is normally flushed but is
not guaranteed (the tab may be killed, the network may be down). The
browser closing the socket without a BYE leaves SIP.js with nothing more to
do.

Engine safety net: set `rtp_timeout=30` and `rtp_timeout_hold=300` on
WEBRTC endpoints through the projector (columns exist in the realtime
`ps_endpoints` schema), included in the drift check so `reconcile`
repairs a stale row. With media gone the engine hangs the channel up, which
BYEs the far end within the timeout. Numbers per OQ-1 as decided (30 s / 300 s; revisitable, see proposal). Session
timers are not used: they need the browser leg to refresh, and a hung UA
would have to be detected by the same timeout anyway.

Why not `core/conf`: endpoints are realtime rows written by the projector,
not static config; the global `core/conf/pjsip.conf` only holds transports.
The change is therefore in `api/internal/pbx/acl/asterisk`, not `core/`.


**Corrected during apply (task 2.2):** the `ps_endpoints` realtime table
did not have `rtp_timeout` / `rtp_timeout_hold` (it grows column by
column as features need them), so migration 0030 adds both as nullable
INTEGERs (no new grant: `asterisk_engine` has table-level SELECT from
0004). WEBRTC rows get 30 / 300; SIP rows stay NULL (no timeout). Both
columns are part of `DiffExtension`, so reconcile reports and repairs a
stale row; existing rig rows pick the values up on reconcile or the next
save.

## D4. Testing the unload

A real unload cannot be driven from jsdom as a page death, so:
C: `pagehide` dispatched on `window` calls `endForUnload` once, only when
a call is in progress, and removes its listener on disconnect. B: a mocked
signalling transport asserts a BYE frame was sent on `page.close({
runBeforeUnload: false })`/reload (Chromium delivers pagehide). R: two real
browsers on the rig; browser A reloads mid-call and browser B sees the
call end in under 3 s (the BYE path); a second case kills A's tab's network
(context `setOffline`) and then closes it, and B's call ends within the
rtp_timeout plus a margin (the safety net). The R case for the timeout is
slow (about 35 s) and is the one test run only at change end.

## Risks

- The engine timeout also ends a call where the browser tab is frozen in
  the background for more than 30 s. Accepted for a hung leg; it is the
  point of the setting. OQ-1 sets the value (30 s / 300 s).
- `endForUnload` racing a reload that restores the page (bfcache): the call
  is ended; decided per OQ-2: yes, the call ends.
