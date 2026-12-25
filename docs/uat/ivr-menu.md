# UAT — IVR menu (D-90)

1. Create two extensions and a flow on a spare DID with prompt
   `sound:demo-congrats`, menu `1=<first>`, `2=<second>`, timeout 5,
   no-input and invalid to the first extension. Publish.
2. Call the DID from a desk phone. Expect the prompt, then press `1`;
   the first extension rings and answers with audio both ways.
3. Repeat and press `2`; the second extension rings.
4. Press no digit; after the timeout the no-input destination rings.
5. Press `9`; the invalid destination rings.
6. Set the flow closed for now (or test on a holiday); the closed
   destination rings and no prompt is played.
7. Roll back to the previous revision during a new call; the live call
   keeps its menu, the next call uses the old revision.
8. A playback failure (remove the sound file) ends the call with a stable
   reason and never rings a random extension.
9. Republish without edits (console-review-fixes, R5). In the console,
   open Call flows, choose **Publish…** on the flow from step 1 and
   submit it without changing a field. Expect:
   - the Versions dialog lists both versions, the new one active, and
     both show the same prompt, menu, timeout and no-input and invalid
     destinations;
   - calling the DID again plays the prompt, and pressing `1` rings the
     first extension with audio both ways (the menu still routes digit
     1).

## Executed record

| Step | Date | Who | Result |
|---|---|---|---|
| 9. Republish without edits; the menu still routes digit 1 | | Owner, on a real handset | **OWNER STEP, pending.** The automated tiers prove the data path: the C test "republishes a flow with a menu unchanged", the B and R specs in `console/e2e/flows*.spec.ts`, and the Go integration test `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks`. Pressing `1` on a handset has not been run |
| 9. Republish without edits; the Versions data (console half) | 2026-12-25 | Product owner (console-review-fixes 6.2), Playwright on the rig | **Passed (console half).** As the tenant administrator, Publish… opened prefilled with `1=<first>, 2=<second>` and timeout 7; submitting unchanged made v2 active, and ListFlowVersions returned a v2 config equal to v1 (prompt, menu, timeout, no-input, invalid). The handset half above stays **OWNER STEP, pending**; it is non-blocking for acceptance because the C, B, R and Go integration tests listed above cover the data path from the dialog to the stored revision |
