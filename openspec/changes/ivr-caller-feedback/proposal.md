# Proposal — ivr-caller-feedback

## Why

`pbx-ivr-flow-graph` acceptance (2026-12-25) left three things at the edge
of the menu that a caller or an administrator notices:

- **F1.** A caller who presses a wrong key hears the same prompt again with
  no word that the key was wrong (VitalPBX and FreePBX announce it).
- **Gap G1.** The re-prompt is proven at unit and integration only. No
  carrier call is proven to hear the prompt again and then reach the
  fallback (PROGRESS gap "No e2e for the IVR re-prompt").
- **F-A, publish half.** A refused publish should name the field. Task 3.4
  already places a refusal that names a node on that node's first field
  (`serverProblem`); what is proven, and whether that holds for a menu
  without a prompt on a real API, is the open question (PROGRESS gap).

## What changes

1. **Invalid-option announcement.** When a menu re-prompts after an
   invalid key (including a direct-dialled number no extension has), the
   interpreter first plays a stock announcement, then the prompt. It plays
   only when a re-prompt follows, never before a fallback or hang-up. No
   new asset: `pm-invalid-option` is an Asterisk core sound that exists on
   the rig (`/var/lib/asterisk/sounds/en/pm-invalid-option.gsm`). No-input
   re-prompts stay silent: neither PRD US-03.7/AC-03.x nor the acceptance
   asks for an announcement there (stated choice; see design D2).
2. **Carrier e2e for the re-prompt.** One test where a carrier call sends
   no digit, and one where it sends a wrong digit, hears the prompt again
   (and the announcement for the wrong digit), then takes the fallback.
3. **Publish refusal on the node's field (gap only).** Task 1 of this
   change measures what already works (C, B and a real-API walk) for a menu
   or play step without a prompt and the other node field errors, and fixes
   only what is missing (expected: the field is not marked invalid or
   focused for the prompt case, and the mapping reads message text).

## Out of scope; owner questions

- **Q1 (F2).** A named "repeat this menu" / "go back" choice in the editor.
  Achievable today with a goto; should it be a labelled option? Owner call.
- **Q2 (F4).** An allow list to restrict direct dial to some extensions
  (3CX/VitalPBX have it). Acceptable for R1.0; owner call on priority.
- **Q3.** Should a no-input re-prompt also announce ("I did not hear
  anything")? Needs a second core sound and an owner choice; not assumed.
- Prompt picker with friendly names (F3) waits for prompt upload.

## Scope notes

- v1-converted menus have Retries 0, so they never re-prompt and never
  play the announcement: today's behaviour is kept with no flag.
- No migration, no new dependency, no API change for items 1 and 2.
