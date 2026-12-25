# Acceptance map: console-a11y-scan

Written at propose time (D-94, `docs/TESTING.md` §8). Authority:
`docs/PRD.md` §14 (accessibility), `docs/hld/19-console-ui-architecture.md`
§7 and `docs/DECISIONS.md`. Verdicts are filled at task 1.4: `accepted`,
`rejected (reason)` or `blocked (OWNER STEP)`.

| # | Delta-spec scenario | PRD / HLD | Persona at UAT | Expected observable outcome | Verdict |
|---|---|---|---|---|---|
| S1 | A screen without violations passes | PRD §14 (screen-reader labelling, WCAG AA); HLD-19 §7 | Tenant administrator | `make console-e2e` and `make console-integration` are green with no `console-a11y-scan` exclusion left. Two fixed screens work by keyboard alone and read correctly with a screen reader. | |
| S2 | A violation fails the test that rendered it | PRD §14 | Partner engineer (reads the CI output) | The proof spec's failure text names the rule, the element and a help link a developer can act on. | |
| S3 | An expired exclusion fails the run | D-103; D-71 exception discipline | Partner engineer | Setting an entry's expiry to yesterday fails the browser run, naming the entry and its owner. | |
| S4 | A spec that skips the fixture is caught | D-93 (tests are not optional) | Partner engineer | A new spec importing from `@playwright/test` fails `npm test`, naming the file. | |

No catalogue flow (HLD-20) changes: this change adds a quality gate and
fixes markup. It adds no new behaviour.
