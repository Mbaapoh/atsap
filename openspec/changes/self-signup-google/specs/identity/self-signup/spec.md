## Purpose

A public "Sign up with Google" lets a person with a verified Google
account create a new trial company and become its administrator, behind
an installation switch that is off by default, rate limits, domain lists
and an audit trail (D-110).

## ADDED Requirements

### Requirement: Self sign-up is an installation setting that is off by default

The system SHALL keep self sign-up switched off on every installation
until a platform administrator turns it on through the public API. The
public sign-in options SHALL report sign-up as available only when it is
on and the installation's Google client is configured, and the console
SHALL offer "Sign up with Google" only then. While sign-up is off, the
sign-up RPC SHALL refuse and SHALL create nothing. Only a principal with
a system-scope binding SHALL read or change the setting.

#### Scenario: A new installation does not offer sign-up
- **WHEN** an installation has never changed its sign-up setting
- **THEN** the public sign-in options report sign-up unavailable, the console shows no "Sign up with Google", and a direct call to the sign-up RPC is refused with "Sign-up is not available"

#### Scenario: Turning sign-up on offers it
- **WHEN** a platform administrator turns sign-up on and Google is configured
- **THEN** the public sign-in options report sign-up available, and the console shows "Sign up with Google" on the sign-in page

#### Scenario: Sign-up needs Google
- **WHEN** sign-up is on but the installation has no Google client
- **THEN** the options report sign-up unavailable and the sign-up RPC is refused

#### Scenario: A tenant administrator cannot change the setting
- **WHEN** a tenant administrator without a system-scope binding asks to turn sign-up on
- **THEN** the request is refused as permission denied and the setting is unchanged

### Requirement: A verified, unknown Google account creates a trial company with its administrator

When sign-up is on, the system SHALL accept a company name and the
acceptance of the current terms, send the visitor to Google with a bound,
single-use authorization request, and on the callback SHALL require
Google's verified email. For a Google account that is linked to no person
and whose email belongs to no person, the system SHALL create in one
atomic operation:

- a trial tenant with the company name and the installation's sign-up
  residency zone;
- a person with no password, linked to the Google account by issuer and
  subject;
- that person's membership holding `TENANT_ADMIN`;
- the trial record;
- the tenant's outbound protection with trial values.

It SHALL then start the person's session in that tenant. A failure at any
step SHALL leave none of these records.

#### Scenario: A new person signs up
- **WHEN** a visitor enters "Acme Dental", accepts the terms and completes Google with an unknown, verified account
- **THEN** a tenant "Acme Dental" exists as a trial, the person is its tenant administrator with Google linked and no password, and the console opens signed in to that tenant showing the trial's days left

#### Scenario: An unverified Google email is refused
- **WHEN** the callback's ID token reports the email as not verified
- **THEN** sign-up is refused with the same answer as a refused Google sign-in and nothing is created

#### Scenario: The company name is required and bounded
- **WHEN** the company name is empty, only spaces, or longer than 100 characters
- **THEN** the request is refused before Google with "Enter your company name (up to 100 characters)"

#### Scenario: The terms must be accepted
- **WHEN** the visitor has not accepted the current terms
- **THEN** the request is refused before Google with "Accept the terms to continue"

#### Scenario: Creation is all or nothing
- **WHEN** any part of the creation fails after the tenant row was written
- **THEN** no tenant, person, membership, link, trial or policy remains, and the visitor is told "We couldn't create your company. Try again"

#### Scenario: A replayed sign-up callback creates nothing
- **WHEN** a completed sign-up callback is opened again
- **THEN** it is refused as a replayed Google callback and no second tenant is created

### Requirement: Signing up never duplicates a person or a company

The system SHALL never create a second person for an email, and SHALL
never create a second trial for the same Google subject or the same
canonical mailbox. The canonical mailbox is the email lowercased, with
any `+tag` removed, and for Gmail with the dots removed as well. A Google
account already linked to a person SHALL be signed in as that person
instead of signing up. An email that belongs to a person not linked to
this Google account SHALL be told to sign in and link Google, and SHALL
never be linked by matching the email (D-67).

#### Scenario: A linked person who signs up is signed in
- **WHEN** a person already linked to Google uses "Sign up with Google" with that account
- **THEN** they are signed in to their existing memberships, no tenant is created, and the console says "You already have an account, so we signed you in"

#### Scenario: An existing email is told to sign in
- **WHEN** the verified Google email belongs to a person who is not linked to this Google account
- **THEN** nothing is created or linked, and the console says "An account with this email already exists. Sign in, then link Google from Account"

#### Scenario: One trial per mailbox
- **WHEN** a different Google account whose canonical mailbox matches a mailbox that has already had a trial signs up
- **THEN** sign-up is refused with "This email has already had a trial" and nothing is created

#### Scenario: An expired trial cannot be restarted by signing up again
- **WHEN** the administrator of an expired trial uses "Sign up with Google" again
- **THEN** no new tenant is created and they are told their trial has ended and whom to contact

### Requirement: Sign-up respects the installation's licence

Each trial SHALL be a tenant under the installation's tenant cap. When
the cap is reached, or no licence is applied, sign-up SHALL be refused
with a neutral message before Google, SHALL create nothing, and SHALL
record the refusal for the platform administrator.

#### Scenario: The tenant cap closes sign-up
- **WHEN** the installation holds as many tenants as its licence allows and a visitor signs up
- **THEN** the request is refused with "Sign-up is closed right now" and the refusal is audited with the entitlement reason

#### Scenario: No sign-up before a licence
- **WHEN** the installation is in Setup and sign-up was turned on
- **THEN** sign-up is refused and nothing is created

### Requirement: Sign-up is rate limited per source and across the installation

The system SHALL limit sign-up attempts per source address and per
installation:

- per address: at most 10 begun sign-ups an hour and 3 completed trials a
  day;
- per installation: at most 20 new trials an hour and 100 a day.

Each limit SHALL be adjustable in the sign-up setting. A refused attempt
SHALL get the same answer whatever the reason, SHALL say when to retry,
and SHALL create nothing. Throttle keys SHALL be digests, never the
address or the email.

#### Scenario: One address is throttled
- **WHEN** one address begins an 11th sign-up within an hour
- **THEN** the request is refused with "Too many sign-up attempts. Try again later" and a retry time, and an attempt from another address still succeeds

#### Scenario: The installation-wide limit holds
- **WHEN** 20 trials were created in the last hour from different addresses
- **THEN** the next sign-up is refused with the same message and the platform administrators are alerted at most once an hour

#### Scenario: Throttle state holds no personal data
- **WHEN** the throttle store is read
- **THEN** it contains digests and counters only, with no email and no address

### Requirement: Email domains can be allowed or blocked

The sign-up setting SHALL hold an optional allow-list and a block-list of
email domains. When the allow-list is not empty, only its domains SHALL
sign up. The block-list SHALL be seeded with known disposable-mail
domains, which a platform administrator MAY extend or trim. Domains SHALL
match exactly or as a parent domain, without regard to case.

#### Scenario: A disposable domain is refused
- **WHEN** the verified Google email's domain is on the block-list
- **THEN** sign-up is refused with "Use a work or personal email that isn't temporary" and nothing is created

#### Scenario: An allow-list restricts sign-up
- **WHEN** the allow-list holds `example.cm` and a `gmail.com` account signs up
- **THEN** sign-up is refused with "Sign-up isn't open to this email domain"

#### Scenario: A subdomain matches its parent
- **WHEN** the block-list holds `mailinator.com` and the email is at `eu.mailinator.com`
- **THEN** sign-up is refused

### Requirement: Every sign-up attempt is audited

The system SHALL record each sign-up that creates a tenant as one audit
entry in the new tenant (`tenant.signup`, actor: the new person). The
entry SHALL hold the company name, the email domain, the trial's end and
limits, and a digest of the source address. Each refused sign-up SHALL
be recorded as an authentication event with its reason code. No audit
entry or event SHALL contain a token, code, state, verifier or nonce.

#### Scenario: A successful sign-up is audited in the new tenant
- **WHEN** a sign-up creates a tenant
- **THEN** that tenant's audit log has exactly one `tenant.signup` entry naming the person, the trial end and the limits

#### Scenario: A refused sign-up leaves an event
- **WHEN** a sign-up is refused for a blocked domain
- **THEN** an authentication event records the refusal reason without the email, token or state

### Requirement: The sign-up endpoint is watched at the edge

The deployment SHALL ship a CrowdSec scenario over the reverse proxy's
access log. It SHALL ban an address that sends more than 20 requests to
the sign-up RPC within 10 minutes. The deployment's own addresses and
the owner's allow-list SHALL never be banned.

#### Scenario: A burst of sign-up requests is banned
- **WHEN** the scenario replays 21 sign-up requests from one address within 10 minutes
- **THEN** CrowdSec raises a ban decision for that address

#### Scenario: Normal use is not banned
- **WHEN** the scenario replays 20 such requests within 10 minutes
- **THEN** no decision is raised
