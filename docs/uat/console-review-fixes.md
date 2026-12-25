# UAT — console review fixes (PROGRESS R5–R7)

Who: the tenant administrator (an agent for step 8, an employee with a
browser phone for steps 13–15). Where: the console at
http://localhost:5173 on the dev rig. Acceptance map:
`openspec/changes/console-review-fixes/acceptance.md`.

## Procedure

**Call flows**

1. Open Call flows and choose **Publish…** on a flow that has a menu.
   Expect the dialog to show the flow's menu, prompt, timeout and no-input
   and invalid destinations as they are now.
2. Submit without changing anything. Expect a new version, active, and
   Versions showing the same configuration as the previous one. (Calling
   the DID and pressing `1` is `docs/uat/ivr-menu.md` step 9, an OWNER
   STEP.)
3. In Publish…, set the menu to `1=<an extension>, 2=9999` and submit.
   Expect "Menu entry "2=9999" names no extension of this tenant." under
   the menu, and nothing sent.
4. Set the menu to `1=<ext>, 1=<other ext>` and submit. Expect "Digit 1 is
   used more than once in the menu.", and nothing sent.
5. Clear the prompt (menu still set) and submit. Expect the refusal inside
   the dialog, focused, with your input kept.
6. Open Versions and choose **Roll back** on v1, then Cancel. Expect the
   question to name the flow and v1, and the active version unchanged.
7. Roll back again and accept. Expect v1 active and a "rolled back to v1"
   notice.
8. Choose **Add flow** with the DID of an existing flow. Expect the
   refusal inside the Add dialog, with your input kept.
9. Sign in as an agent. Expect no Call flows in the navigation; opening
   /flows says administrator rights are needed.

**Outbound protection** (Trunks & routes)

10. Enter a daily cap of `5.25`, threshold `0`, hours 22:00–06:00, save
    and reload. Expect the same values back; the hint says "Same units as
    route cost".
11. Enter `-1`, then `abc`, as a cap; then `+44, 9a` as blocked prefixes.
    Expect a field error each time and nothing saved.

**Reports**

12. Filter the calls by date. Expect Direction to read Inbound, Outbound or
    Internal, the end reason in words ("Caller did not answer"), an
    unknown reason as "Other" with the server's value as a tooltip, and
    Export CSV to download.

**Browser phone**

13. Connect the browser phone and sign out. Expect the next sign-in to see
    the phone disconnected and the engine to hold no contact.
14. With two tenants, connect in one and switch to the other. Expect the
    phone disconnected.
15. During a browser-phone call, choose Sign out. Expect "Signing out will
    end your call. Sign out anyway?"; Cancel keeps the call; accepting
    signs out and the other side hangs up.

**Ownership and Google**

16. Assign an extension to a user, then unassign it. Expect "Assigned to
    <name>" then a cleared row, and one audit entry each.
17. Google sign-in from a deep link returns to that page
    (`docs/uat/google-sign-in.md`, OWNER STEP with a real Google account).

## Executed record

2026-12-25, product owner (task 6.2), Playwright (Node 24.21.0,
`--workers=1`) against the rig. The rig R specs `flows`,
`outbound-protection`, `reports`, `browser-phone` and `ownership` were run
(9 passed), the B specs `google`, `flows`, `outbound-protection` (16
passed), plus a scratch persona walk (not committed) for the steps those
specs do not drive.

| Step | Result | Observed |
|---|---|---|
| 1 | Passed | Dialog prefilled `1=819433, 2=829433`, timeout 7 |
| 2 | Passed | v2 active; ListFlowVersions v2 config equals v1 (R spec) |
| 3 | Passed | `Menu entry "2=9999" names no extension of this tenant.`; 0 PublishFlow requests |
| 4 | Passed | `Digit 1 is used more than once in the menu.`; 0 requests |
| 5 | Passed, finding F-A | Alert in the dialog, focused, input kept; wording is the generic "Some details are not valid. Check them and try again." |
| 6 | Passed | `Roll back Walk line 9433 to v1? Calls to its DID use v1 straight away.`; 0 RollbackFlow requests; API still shows v2 active |
| 7 | Passed | 1 RollbackFlow request; row shows v1; notice "Call flow … rolled back to v1." |
| 8 | Passed, finding F-A | Add dialog stays open with DID and name kept; alert "Some details are not valid…" does not say the DID is taken |
| 9 | Passed | Agent nav: Overview, Users, Extensions, Trunks & routes, Call history, Reports, Account. /flows: "Managing call flows needs administrator rights. Ask a tenant administrator to change routing."; 0 flow or holiday requests |
| 10 | Passed | Read back 5.25, 0, 22:00, 06:00; GetOutboundPolicy `5250000`; hint "Same units as route cost; 0 means unlimited" |
| 11 | Passed | `-1` and `abc`: "Enter 0 or more, like 5.25 (up to 6 decimals); 0 means unlimited."; `9a`: "Not a prefix: 9a. Use digits with an optional leading +, like +1900."; 0 save requests |
| 12 | Passed | R spec: Outbound/Inbound/Internal, "Hung up", "Caller did not answer", "Other" titled `carrier_said_no`; CSV `call-records.csv` |
| 13 | Passed | R spec: engine contacts empty after sign-out |
| 14 | Passed | R spec: engine contacts empty after tenant switch |
| 15 | Passed, finding F-B | Confirm text as expected; Cancel kept the call (far end still "In call"); accepting signed out and the far end hung up |
| 16 | Passed | R spec ownership: Assigned to, unassigned, both audit entries |
| 17 | Mocked passed; live **OWNER STEP, pending** | B `google.spec.ts` 6 passed (returnTo, `//evil` → /, refusal wording) |

Findings (usability, non-blocking):

- **F-A.** A refused publish or create says only "Some details are not
  valid. Check them and try again." The administrator cannot tell a taken
  DID from a missing prompt or destination. 3CX names the field. Suggest
  mapping the server's field violation to a field error.
- **F-B.** Away from /phone (on Account) there is no visible sign of the
  call in progress; the confirm is the first cue. 3CX and VitalPBX keep a
  call bar on every page. Separately, a full page reload during a browser
  call left the far end "In call" for more than 10 s (no BYE). Both are
  outside R5–R7; candidates for the DTMF/ringtone softphone change.
