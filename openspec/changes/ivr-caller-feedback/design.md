# Design — ivr-caller-feedback

D-90, D-91 and pbx-ivr-flow-graph D3/D8 stand.

## Facts found

- `stepMenu` (`api/internal/pbx/domain/interpreter.go`) re-prompts with
  `[StopPlayback, Play(prompt), StartTimer]` and attempts+1 while
  `attempts < Retries`, for invalid input, a failed direct-dialled number
  (`RouteFailed`) and timeouts alike (D3 as built, 4.1).
- The session (`telephony/application/ivr.go`) starts one playback per
  `Play` and tracks it in `ivrPlaying` so a PlaybackFinished of an old
  prompt cannot step the wrong visit.
- The rig has `pm-invalid-option.gsm`, `invalid.gsm`, `pbx-invalid.gsm`.
- The carrier test script (`pbx/e2e/ivr_test.go` `callerScript`,
  `callWithDigits`) sends RFC 4733 digits at given times; the engine's
  ARI Play requests are observable from the rig as in the existing DTMF
  tests (task 1.2 chooses the assertion: playback count via the test's ARI
  event tap or call-record reason).

## D1. The announcement is part of the Play command

`Command{Kind: Play}` gains `Announce string` (empty by default). On an
invalid-input re-prompt the interpreter emits
`[StopPlayback, Play{Announce: "sound:pm-invalid-option", Prompt}, StartTimer]`.
The session starts ONE playback whose media list is announcement then
prompt (ARI `media` accepts several URIs, played in order), so there is a
single playback id and the `ivrPlaying` guard is unchanged. If the ARI
client takes one URI only, task 1.1 extends `ari.Client.Play` to take a
list (no dependency, small). Rejected: two Play commands (two playback
ids; the first finishing would step the menu early).

The constant lives in the domain next to the reasons
(`AnnounceInvalidOption`), not in flow data: it is not an editable field,
so AC-10.6 (nothing reveals the engine) is unaffected; it is engine-side
only.

## D2. When it plays

- Invalid key, or a direct-dial number no extension has, with
  `attempts < Retries`: announcement then prompt.
- No-input timeout re-prompt: prompt only (stated choice, owner question
  Q3). The announcement is about a wrong choice, and the PRD does not ask
  for one on silence.
- The miss that exhausts the retries takes the fallback with no
  announcement (it never plays a prompt to follow it).
- v1-converted menus (Retries 0) never re-prompt, so they never play it.
  Today's behaviour kept without a flag.
- A matched key never plays it.

## D3. Publish refusals on the node's field (measure first)

`flowRefusal` reads the node from the server's message text (`node "x"`)
and `serverProblem` places it on `stepTarget(node)`, the step's first
field (Prompt for menu and play). Task 3.1 writes the failing checks
(component and mocked Playwright) that a prompt refusal marks the Prompt
field `aria-invalid`, focuses it, wires `aria-describedby`, keeps the
input and leaves the dialog open (today the mocked test asserts only the
alert text, not the field). Fix only what fails. Whether to replace
message parsing with a typed detail (as `NumberTaken`) is decided by the
result: if parsing is shown to work for every refusal reason the editor
handles, it stays and the typed detail is recorded as a follow-up, not
built here.

## Corrected during apply: the menu timer starts after the prompt (task 1.5)

Refines pbx-ivr-flow-graph D3 as built (4.1), which re-prompted with
`[StopPlayback, Play, StartTimer]` and ignored PlaybackFinished at a menu.
D-90 did not fix when the timer starts relative to the prompt; the 1.3
e2e found that starting it with the prompt left ~0.4 s of a 5 s timeout
after the 4.6 s announced re-prompt. As built now:

- A menu step that plays emits `Play` only (entry: `[Answer, Play]`;
  re-prompt: `[StopPlayback, Play{Announce?}]`). PlaybackFinished at a menu
  returns `[StartTimer(timeout)]` (default 5 s) with the attempts
  unchanged. A key during the prompt still stops it and decides.
  PlaybackFailed still ends the call `ivr_prompt_failed`.
- The session arms the timer from that step. A finish that overtakes the
  play response is buffered and replayed (3.2), so it still arms the timer
  exactly once; generation-checked timers, attempts and the direct-dial
  inter-digit timer are unchanged.
- Safety bound: while a prompt plays and no other timer runs, the session
  arms `maxIVRPromptDuration` (120 s,
  `telephony/application/ivr.go`). If the finish never arrives, at the
  bound the session stops the playback and steps PlaybackFinished, so a
  menu arms its no-input timer and a play node moves on; the caller is
  never held forever. A real finish (or a key) cancels the bound.

**Behaviour change for converted v1 menus (stated explicitly).** The D-90
code, and so every revision converted from v1, armed the no-input timer
together with the prompt. After this task a converted menu times out N s
after its prompt *ends*, the same as a new menu. Routing is unchanged:
the same digit still reaches the same destination and the fallbacks are
the same, which `TestConvertV1_RoutesIdenticallyToV1` checks against the
v1 oracle, now including the prompt-finished event. Only the time a
silent caller waits before the no-input branch grows by the prompt's
length. This is deliberate: a caller always gets the whole timeout to
answer. D-90 does not fix the timer's start, so no decision is reversed.

