# console/accessibility Specification

## Purpose
Keeps every console screen usable by keyboard and assistive-technology
users by holding it to WCAG 2.2 A and AA (PRD §14, HLD-19 §7) on every
change: each browser test scans the screen it ends on, a violation fails
the build, and an exception is only ever named, reasoned and expiring
(D-103).

## Requirements

### Requirement: Every console screen passes an automated accessibility scan

Every console Playwright browser test, in both the mocked-transport
project and the rig project, SHALL run an automated accessibility scan
against the WCAG 2.0, 2.1 and 2.2 level A and AA rules once the page settles at
the end of the test. Any violation SHALL fail that test, and the failure
SHALL name the rule, the offending elements and the rule's guidance link.
A violation SHALL be fixed in the console. A rule MAY be excluded only
through one exclusion list, where each entry names the rule, its scope, a
reason, an owner and an expiry date. An entry past its expiry SHALL fail
the run. A console browser spec that does not use the shared scanning
fixture SHALL fail the console's component test suite.

#### Scenario: A screen without violations passes
- **WHEN** a browser test ends on a console screen that meets the WCAG 2.2 A and AA rules
- **THEN** the scan finds no violation and the test passes

#### Scenario: A violation fails the test that rendered it
- **WHEN** a browser test ends on a page with an unlabelled form field
- **THEN** the test fails and the report names the `label` rule, the field's selector and the guidance link

#### Scenario: An expired exclusion fails the run
- **WHEN** an exclusion list entry's expiry date is in the past
- **THEN** the browser run fails and names the entry, its owner and its expiry

#### Scenario: A spec that skips the fixture is caught
- **WHEN** a console browser spec imports its test function directly from Playwright instead of the shared fixture
- **THEN** the console component test suite fails and names the spec
