## Why

The 2026-11-07 console review (PROGRESS R5–R7) found a live data-loss bug
and unproven screens in the console changes of 2026-11-02 to 2026-11-05.
Republishing a call flow from the console silently deletes its IVR menu,
because `useFlows` drops the menu fields when it reads the flow list
(`console/src/features/flows/adapter.ts`). Errors from creating or
publishing a flow render behind the open modal, so the administrator sees
nothing. Six screens were ticked with component tests only, against the
"every tier green" rule. This has to close before `pbx-ivr-flow-graph`
rebuilds the Call flows editor, so the new editor starts on a tested base.

## What Changes

- **R5, High.** Call flows: the edit dialog starts from the flow's full
  active revision (menu, timeout, no-input and invalid destinations), so a
  republish without edits publishes the same configuration. Create and
  publish failures show inside the open dialog.
- **R6, High (proof debt).** Browser specs on mocked transport (`e2e`
  project) and real-API rig specs (`integration` project) for Reports,
  Call flows (with the IVR menu), Outbound protection, extension ownership
  ("Assigned to"). Google sign-in gets a browser spec on mocked transport;
  the rig has no stub OIDC issuer (design D10), so live Google stays the
  manual UAT.
- **R7, Medium.**
  - A menu entry that does not parse, or names an unknown extension, is
    refused in the dialog with a field error; it is never dropped.
  - Rolling back a flow asks for confirmation.
  - Call flows (and so the holiday form) is offered to administrators
    only, matching the server, which refuses flows and holidays to
    everyone else.
  - Outbound protection takes spend caps in route-cost units (as routes
    do) and refuses what the server would refuse, before sending, with
    field errors.
  - The browser phone unregisters and forgets its session on sign-out,
    session end and tenant switch (HLD-19 §6), and asks before ending a
    call in progress.
- **R7, Low.**
  - Reports shows direction and end reason in console words, not raw
    enums.
  - The Google callback returns the person to the page they started from
    (`returnTo`), and its errors use the console's sign-in wording.
- **Out of scope:** the in-call DTMF keypad and the ringtone. They need
  their own change because they touch the media path.

No API, proto or database change. The server already validates menus and
outbound policy; the console now stops bad input before it leaves the
browser and stops dropping good input.

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `pbx-core/call-flows`: editing an existing flow starts from its whole
  active revision; rollback is confirmed; malformed menu entries are
  refused, never dropped; Call flows is offered to administrators only.
- `pbx-core/call-placement`: outbound protection caps are entered in
  route-cost units and validated before save.
- `identity/sessions`: ending the session, or switching tenant, ends the
  browser phone's registration, with a confirmation during a call.
- `identity/authentication`: Google sign-in returns to the page it
  started from, and explains refusals in console wording.
- `reporting/call-records`: records show direction and end reason in
  plain words; an unknown value shows "Other" with the raw value kept.

## Impact

- **Code:** console only, in `console/src/features/flows/`,
  `features/telephony/OutboundProtectionSection.tsx`, `features/softphone/`,
  `features/reports/` and `features/auth/GoogleCallbackPage.tsx`, with new
  Playwright specs in `console/e2e/`.
- **APIs, dependencies and database:** no API, dependency or schema
  change. One server defect was found by the rig spec and is fixed here
  (task 1.3a): `ListFlowVersions` returned 500 because the store's query
  missed the menu columns added by D-90.
- **Docs:** PROGRESS (R5–R7 closed), HANDOFF §1 row 0, and
  `docs/uat/ivr-menu.md`, which gains a republish step.
- **Decisions:** none new. D-85 (fraud guard), D-90 (IVR menu) and HLD-19
  §6 (session-bound softphone) are applied, not changed.
