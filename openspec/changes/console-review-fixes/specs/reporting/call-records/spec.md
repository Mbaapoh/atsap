## ADDED Requirements

### Requirement: Call records are shown in plain words

The console SHALL show a record's direction and end reason as plain
words (for example "Inbound", "Outbound", "Internal"; "Caller hung up",
"No answer"), never as raw API enum names. An unknown value SHALL be
shown as "Other", not as the enum. The CSV export is unchanged.

#### Scenario: Directions read as words
- **WHEN** Reports lists an outbound call
- **THEN** its Direction cell reads "Outbound", not `CALL_DIRECTION_OUTBOUND`
