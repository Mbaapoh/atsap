## ADDED Requirements

### Requirement: Call records are shown in plain words

The console SHALL show a record's direction and end reason as plain
words (for example "Inbound", "Outbound", "Internal"; "Caller hung up",
"No answer"), never as raw API enum names. A value the console does not
know SHALL be shown as "Other", with the server's value available on the
cell (for example as its tooltip), so it is never hidden. The CSV export
is unchanged and keeps the raw values.

#### Scenario: Directions read as words
- **WHEN** Reports lists an outbound call
- **THEN** its Direction cell reads "Outbound", not `CALL_DIRECTION_OUTBOUND`

#### Scenario: End reasons read as words
- **WHEN** Reports lists a call that ended with `caller_no_answer`
- **THEN** its Ended cell reads a plain phrase such as "Caller did not answer"

#### Scenario: An unknown value is still visible
- **WHEN** Reports lists a call whose end reason the console does not know
- **THEN** the cell reads "Other" and exposes the server's value
