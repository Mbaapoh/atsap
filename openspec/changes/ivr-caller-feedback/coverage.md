# Coverage — ivr-caller-feedback (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), E carrier e2e
(`api/internal/pbx/e2e/ivr_test.go`), C console component, B Playwright
mocked, R real API (`flows.rig.spec.ts`), A UAT (`docs/uat/ivr-menu.md`).
Test names are proposed; qa-engineer fixes them at 0.1. Files marked
*(new)* do not exist today.

Scenario count: **3 new + 1 new on the console field + 1 play prompt = 5 added**, 2 existing
scenarios restated, in `specs/pbx-core/call-flows/spec.md`.

| Scenario | Tiers | Tests |
|---|---|---|
| A wrong key is announced before the re-prompt | U, I, E, A | U `TestStepMenu_InvalidKeyRepromptAnnounces` incl. unknown dialled number (`domain/interpreter_test.go`); I `TestIVR_InvalidKeyPlaysAnnouncementThenPrompt` (`telephony/application`, one playback, media order); E `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback` *(new)* |
| A timeout re-prompts without the announcement | U, E | U `TestStepMenu_TimeoutRepromptIsSilent`; E `TestIVR_CarrierNoDigitRepromptsThenFallback` *(new)* |
| The last miss falls back without the announcement | U | U `TestStepMenu_LastMissNoAnnouncement` |
| A converted v1 menu is unchanged | U, I | U `TestStepMenu_RetriesZeroNoAnnouncement`; I existing converted-v1 test still green |
| A refused prompt is shown on the node's field | C, B, R | C `FlowEditor places a prompt refusal on the Prompt field` (focus, aria-invalid, aria-describedby, input kept; menu and play); B `flows.spec.ts` "a refused prompt is marked on its field" (extends the alert case); R `flows.rig.spec.ts` publish a menu without a prompt on the real API |
| A play step without a prompt is refused | U, W, C | U `graph_test.go` row "play without prompt"; W `TestFlows_GraphWire` "a play step without a prompt is InvalidArgument naming the node" (`rpc/handler_test.go`); C `serverProblem` names a play step (`draft.test.ts`) |
| Menu revisions refused naming the node (modified requirement) | existing | existing tests unchanged |

## Gaps

- A: handset hearing of the announcement is an owner step (step added to
  `docs/uat/ivr-menu.md`); the file's wording ("not a valid option") is
  confirmed by listening during acceptance.
- No unit test can prove ARI plays several media in order; I and E cover it.
