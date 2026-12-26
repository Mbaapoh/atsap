# Proposal — softphone-keypad-ringtone

## Why

Review 2026-11-07 R7 left one gap open (PROGRESS: "The browser phone has no
in-call DTMF keypad and no ringtone"). Two faults in the browser phone
(D-80, D-81, HLD-19 §6):

1. A person on a browser call cannot answer an IVR menu or enter a PIN:
   nothing sends DTMF. The in-call view has Mute and Hang up only.
2. An incoming browser call is silent. The only cue is the top-bar text
   "Incoming call", so a person in another tab or window misses it.

## What changes

- Console: an in-call keypad on /phone: a labelled group of 12 buttons
  (0-9, *, #). Pressing a key, or typing a key while the keypad has focus,
  sends that digit as RFC 4733 DTMF over the call's media, through the
  existing SIP.js session (`SessionDescriptionHandler.sendDtmf`, which uses
  the RTCDTMFSender, not SIP INFO). It shows a "Digits sent" readout that
  is not a live region, so a screen reader hears the pressed digit and no
  more (see design D2). The keypad is shown only while the call is
  established. Reachable from the in-call region: a "Keypad" link to
  /phone (the region already has Return to call, so this is a cheap
  label-only addition, design D4; no keypad is duplicated in the shell).
- Console: a ringtone for an incoming browser call, synthesised with the
  Web Audio API (no asset, no dependency). It rings while the call is
  `incoming` and stops on answer, reject, cancel or end. It follows a
  persisted Mute-ringtone preference (a checkbox on /phone) and the
  browser autoplay policy: the audio context is created and resumed on the
  first user gesture after load; before that the ring is silently skipped
  and the visual cue stands. It never blocks or throws.
- Engine: the projector pins `dtmf_mode=rfc4733` on WEBRTC endpoints. The
  Asterisk default is already rfc4733, so this changes nothing on the
  wire; it makes the contract explicit, drift-checked and repaired (as
  rtp_timeout was), so a stale or hand-edited row cannot break the keypad.
- Spec: identity/sessions gains two ADDED requirements (keypad, ringtone);
  pbx-core/endpoint-projection MODIFIES "A WEBRTC extension is projected
  for browser media".

## Non-goals

No hold, transfer or call waiting. No DTMF on SIP (desk phone) endpoints
or trunks. No keypad in the shell region itself. No ring on a call that is
not an incoming browser call. No new dependency, no audio file, no change
to D-80, D-81 or D-84. No DTMF tone feedback to the sender beyond the
digit list (local key tones are a non-goal).

## Decisions taken while the owner was away (revisitable; recommended options adopted 2026-12-26, flagged in HANDOFF)

- OQ-1 Key feedback sound: none (recommended: the far end's IVR tones are
  the feedback; local tones add a second audio source and echo risk).
- OQ-2 Ringtone default: on, with a Mute ringtone preference (recommended)
  versus off by default. A default-on ring in an office is a mild
  annoyance; the preference is per browser, in localStorage.
- OQ-3 Ring when the tab is hidden: ring regardless (recommended; the
  page is the only place the call arrives) versus ring only when visible.
  A hidden background tab may throttle timers; the ring uses audio
  scheduling, not timers, so it keeps going. No Notifications API (a new
  permission prompt; separate change if wanted).
- No dependency or security trade-off is involved: the Web Audio API and
  localStorage are platform features; DTMF travels in the already
  DTLS-SRTP-protected media. If the owner wants the projector pin
  dropped as unnecessary, task 2.2 is removed with its spec sentence.
