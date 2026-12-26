# Proposal — softphone-call-presence

## Why

Finding F-B (console-review-fixes acceptance, 2025-12-25; PROGRESS gap).
Two faults in the browser phone (D-81):

1. Away from /phone nothing shows that a browser call is up. The shell's
   `PhoneIndicator` reads "Phone: in call" in a small link, with no
   caller, no timer and no way to hang up. A person who navigates mid-call
   cannot tell who they are talking to or end the call without going back.
2. A full page reload or tab close mid-call sends no BYE, and the far end
   stays in call for more than 10 s. Today the browser tears down the
   WebSocket and the media silently; `SipSoftphone` only sends BYE from
   `hangup()`.

## What changes

- Console: a persistent in-call indicator in the shell, visible on every
  route while a browser call is active: who, a live duration, a "Return to
  call" link to /phone and a "Hang up" button. It is a labelled region with
  a polite live status and is keyboard operable. It does not replace the
  existing top-bar `PhoneIndicator` (the way back and the incoming-call cue)
  and does not duplicate it on /phone, where the page already offers the
  controls.
- Console: on `pagehide` the softphone sends BYE (or CANCEL, or a 486
  reject for an unanswered invitation) best effort, once, then lets the
  page go. No prompt: `beforeunload` is not used to ask (the sign-out and
  tenant-switch confirmations of S10b stay as they are).
- Engine: a vanished WebRTC leg is detected by the engine within a bounded
  time (see design D3: Asterisk's default `rtp_timeout` is 0, so nothing
  ever detects it). The projector sets `rtp_timeout` and `rtp_timeout_hold`
  on WEBRTC endpoints, so a leg whose media stops is hung up and the far
  end is released. This is the safety net for a crash, a lost network or a
  killed tab, where no BYE can be sent.
- Spec: identity/sessions "The browser phone ends with the session or the
  tenant" gains the unload sentence (MODIFIED) and a new requirement for the
  in-call indicator (ADDED); pbx-core/endpoint-projection "A WEBRTC
  extension is projected for browser media" gains the media-timeout
  (MODIFIED).

## Non-goals

No DTMF keypad, ringtone, hold or transfer (call control is ordered
separately). No change to SIP endpoints or trunks. No "reconnect to the
call after reload": a reloaded page cannot resume a WebRTC session.
No new dependency; no change to D-80, D-81 or D-84.

## Decisions taken while the owner was away (revisitable)

The owner asked for unattended work on 2026-12-25/26 with no questions;
these are taken with the recommended values and flagged in HANDOFF for
the owner to confirm or replace (each is a one-line change):

- OQ-1 (availability tuning): `rtp_timeout` 30 s and `rtp_timeout_hold`
  300 s on projected WEBRTC endpoints. Too short drops a call in a brief
  stall or a throttled tab; too long leaves the far end up.
- OQ-2: `pagehide` ends the call even when the page goes into the
  back/forward cache; a frozen page cannot carry media anyway.