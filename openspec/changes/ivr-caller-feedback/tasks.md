# Tasks — ivr-caller-feedback

Shift-left cadence (D-93, `docs/TESTING.md` §8): one task is one commit,
tests written red first by `qa-engineer`, `implementer`, then
`code-reviewer`. Tiers: U unit, I integration (`atsapbx_test`), E carrier
e2e, C console component, B Playwright mocked, R real API, A UAT. Test
plan: `coverage.md`. Handset steps are owner steps; ask before stopping
the owner's phones.

## 0. Test plan

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed; every delta scenario mapped to tiers and named tests (qa-engineer, product-owner)

## 1. Slice: the invalid-option announcement

- [x] 1.1 Domain: `Play` carries `Announce`; `stepMenu` emits it on an invalid-key or failed-dial re-prompt only; constant `pm-invalid-option` (checked present on the rig) — U (table: invalid key, dialled unknown number, timeout, matched key, last retry, Retries 0)
- [x] 1.2 Session and ARI: one playback of announcement then prompt (list media; extend `ari.Client.Play` only if it takes one URI); `ivrPlaying` guard unchanged; a stale PlaybackFinished does not step the new visit — U, I
- [ ] 1.3 Carrier e2e: a wrong digit hears announcement then prompt, then the invalid fallback rings; no digit hears the prompt again (no announcement), then the no-input fallback rings — E (fills gap G1)
- [x] 1.4 Domain: publish refuses a `play` step without a prompt (found at 3.1: today it plays silence), naming the node like the menu case — U, W
- [x] 1.5 The no-input timer starts when the prompt (with any announcement) finishes playing, not when it starts (found at 1.3: a 4.6 s announced re-prompt left ~0.4 s of a 5 s timeout); a digit during the prompt still routes and stops it; a playback that never reports finished is bounded (arm on PlaybackFailed too, and a safety bound) — U (interpreter/session), E (the wrong-digit e2e returns to the default 5 s timeout)

## 2. Slice gate

- [ ] 2.1 Full Go I on `atsapbx_test`, full Go e2e, race, `make quality`; rig proof that the announcement file plays (call record or ARI playback list)

## 3. Slice: a refused node shows on its field

- [ ] 3.1 Measure and fix: failing C and B checks that a prompt refusal (menu and play) and one other node refusal mark the field invalid, focus it, set `aria-describedby`, keep input; fix the gap only; no change if all pass — C, B, R (real API publish of a menu without a prompt)

## 4. Change end

- [ ] 4.1 Full Go I, Go e2e, `make console-check`, console B and R, `make quality`, `make coverage-ratchet`, `make sca`, secrets; `docs/uat/ivr-menu.md` step for the announcement; PROGRESS gaps F1, re-prompt e2e and F-A publish half closed, owner questions Q1-Q3 listed; `make docs`; `openspec validate --specs --strict` — A
