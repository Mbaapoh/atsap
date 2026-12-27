# Queues

## Purpose

Inbound call-centre queues: agents log in at an owned extension and set their state; a flow sends callers to a queue where they hear music and announcements and are offered to agents by the queue's strategy, with a defined end to every wait, dispatch that survives instance loss, an append-only activity log, and a live status view for permitted roles (pbx-queues; LLD-03 §3.1.1 and §3.3; D-100, D-101, D-104).

## Requirements

### Requirement: An agent logs in at an owned extension and sets their state

The system SHALL give each queue member one agent profile with one state
across all queues: `LoggedOut`, `Ready`, `Reserved`, `Busy`, `WrapUp` or
`NotReady` with a reason. An agent SHALL log in through the public API at
an extension they own that has a registered device, and SHALL choose
`Ready` or `NotReady` with a selectable reason. Only `Ready` agents SHALL
be offered queue calls. A logout or `NotReady` requested while
`Reserved`, `Busy` or in `WrapUp` SHALL be stored as pending and applied
when that work ends, and SHALL never end a call (INV-03).

#### Scenario: Logging in makes the agent ready
- **WHEN** a queue member logs in at an extension they own that has a registered device
- **THEN** the agent is `Ready` at that extension, and an `AGENT_LOGIN` event is recorded

#### Scenario: A person in no queue cannot log in
- **WHEN** a person who is not a member of any queue asks to log in
- **THEN** the request is refused with "You are not in any queue"

#### Scenario: An extension with no phone connected is refused
- **WHEN** an agent asks to log in at an owned extension that has no registered device
- **THEN** the request is refused naming the extension, and the agent stays logged out

#### Scenario: One extension serves one logged-in agent
- **WHEN** an agent asks to log in at an extension another agent is logged in at
- **THEN** the request is refused naming the other agent

#### Scenario: Not ready needs a reason from the list
- **WHEN** a ready agent chooses not ready with a reason that is unknown, disabled or a system reason
- **THEN** the request is refused with "Choose a reason from the list" and the agent stays ready

#### Scenario: Ready is refused during a call
- **WHEN** an agent who is `Busy` asks to become ready
- **THEN** the request is refused with "You are on a call"

#### Scenario: Logout during a call is pending
- **WHEN** an agent who is `Busy` logs out
- **THEN** the call continues, the agent shows a pending logout, and the agent is logged out when the call and its wrap-up end

#### Scenario: Wrap-up follows a queue call and can be finished early
- **WHEN** a queue call an agent answered ends and the queue's wrap-up is 15 seconds
- **THEN** the agent is in `WrapUp` for 15 seconds and then `Ready`, or `Ready` at once when the agent finishes wrap-up

#### Scenario: A device that stays offline makes the agent not ready
- **WHEN** a ready agent's extension has no registered device for 60 seconds
- **THEN** the agent becomes not ready with the reason `offline`, and does not become ready again by itself when the device returns

### Requirement: Missed offers pause an agent

The system SHALL count consecutive offers an agent does not answer
(ring timeout, busy, decline, unreachable) and SHALL set the agent
`NotReady` with the reason `missed` when the count reaches the queue's
`autopause_after_missed` (default 2; 0 turns it off). An answered offer
SHALL reset the count. An offer cancelled because the caller left or
another agent answered SHALL NOT count.

#### Scenario: Two missed offers pause the agent
- **WHEN** an agent lets two consecutive offers ring out
- **THEN** after the first the agent is ready again, and after the second the agent is not ready with the reason `missed`

#### Scenario: A cancelled offer is not a miss
- **WHEN** an offer to an agent is cancelled because the caller hung up or another agent answered first
- **THEN** the agent returns to ready and the missed count is unchanged

### Requirement: An agent is reserved by at most one offer at a time

The system SHALL leave `Ready` only through a conditional reservation, so
that two offers can never hold the same agent. A reservation that is not
answered, missed or cancelled before its deadline SHALL be released, and
the agent SHALL return to `Ready`.

#### Scenario: Two offers race for one agent
- **WHEN** two dispatch attempts reserve the same ready agent at the same moment
- **THEN** exactly one reservation succeeds and the other moves to its next candidate

#### Scenario: An orphaned reservation is released
- **WHEN** a reservation's deadline passes with no answer, miss or cancel reported
- **THEN** the agent returns to ready, its entry returns to waiting, and a `RESERVATION_EXPIRED` event is recorded

### Requirement: Agent state is permissioned and tenant-isolated

The system SHALL let an agent change only their own state, SHALL let a
tenant administrator force any agent of the tenant not ready or logged
out (audited with actor, target, from and to), and SHALL refuse a forced
`Ready`. Another tenant's agent SHALL be indistinguishable from one that
does not exist.

#### Scenario: An agent cannot change another agent
- **WHEN** an agent asks to set another agent's state
- **THEN** the request is refused as not permitted

#### Scenario: An administrator forces an agent not ready
- **WHEN** a tenant administrator sets a busy agent not ready with a reason
- **THEN** the agent shows a pending not-ready state, the call continues, and the audit log records the change

#### Scenario: Another tenant's agent is not found
- **WHEN** a person asks for, or changes, an agent of another tenant
- **THEN** the request is answered as not found and no row of the other tenant is read or changed

### Requirement: A tenant administrator configures queues through the public API

The system SHALL let a tenant administrator create, read, update and
delete queues and their members through the public API, with a name
unique in the tenant, one of the strategies `ring_all`, `longest_idle`,
`round_robin`, `fewest_calls`, `linear` or `random`, and every timing and
limit inside its documented range. A queue SHALL require an overflow
destination, and SHALL NOT overflow to itself or through a cycle of
queues. An update SHALL apply to the next offer and announcement, and
SHALL NOT move a caller already waiting. Every change SHALL be audited.

#### Scenario: A queue without an overflow destination is refused
- **WHEN** an administrator creates a queue with no destination for after the maximum wait
- **THEN** the request is refused with "Choose where calls go after the maximum wait"

#### Scenario: A value outside its range is refused
- **WHEN** an administrator saves announcements every 20 seconds
- **THEN** the request is refused naming the field and its range

#### Scenario: A queue cannot overflow to itself
- **WHEN** an administrator saves a queue whose overflow destination is the same queue, or a chain of queues that overflows back to it
- **THEN** the request is refused and nothing is saved

#### Scenario: Concurrent edits are detected
- **WHEN** two administrators edit the same queue and the second saves with a stale version
- **THEN** the second save is refused with "Someone else changed this queue; reload"

#### Scenario: A queue with waiting callers cannot be deleted
- **WHEN** an administrator deletes a queue in which callers are waiting
- **THEN** the deletion is refused stating how many are waiting, and the queue remains

#### Scenario: Adding a member creates their agent profile
- **WHEN** an administrator adds a tenant member who owns an extension to a queue with a penalty and position
- **THEN** the member is listed with that penalty and position, and has an agent profile in `LoggedOut`

#### Scenario: A member without an extension is refused
- **WHEN** an administrator adds a member who owns no extension
- **THEN** the request is refused naming the person

#### Scenario: Queues are isolated per tenant
- **WHEN** a person of one tenant lists, reads, updates or deletes queues or members
- **THEN** only that tenant's queues are visible or changed, and another tenant's queue id is answered as not found

### Requirement: A waiting caller hears music and is offered to agents by the queue's strategy

The system SHALL answer a caller who enters a queue, play the queue's
join prompt when one is set, then music on hold, and SHALL offer the
caller to eligible agents in order of entry priority (higher first) then
waiting time. An eligible agent SHALL be a member enabled in the queue,
`Ready`, with no pending state, at an extension with a registered device,
and, unless the queue rings agents in use, not already on a call. Members
SHALL be tried by the lowest penalty tier that has an eligible agent, and
inside the tier by the queue's strategy. The first agent to answer SHALL
be connected to the caller, and every other leg of that offer SHALL stop
without counting as missed. An unanswered offer SHALL put the caller back
to waiting and re-offer at once to another eligible agent, or after the
queue's retry time.

#### Scenario: Longest idle rings the agent idle longest
- **WHEN** a queue with strategy `longest_idle` has two ready agents and a caller joins
- **THEN** the agent whose last queue call ended earliest (or who has taken none since login) is offered the caller first

#### Scenario: Ring all rings every eligible agent and the first answer wins
- **WHEN** a queue with strategy `ring_all` has two ready agents and one answers
- **THEN** the caller is connected to that agent, the other agent stops ringing, is ready again, and is not counted as missed

#### Scenario: Round robin continues after the last agent offered
- **WHEN** a queue with strategy `round_robin` last offered the member at position 2 of 3
- **THEN** the next caller is offered to the member at position 3, and the one after to position 1

#### Scenario: Linear always tries the first position first
- **WHEN** a queue with strategy `linear` has ready members at positions 1 and 2
- **THEN** every caller is offered to position 1 first

#### Scenario: Fewest calls prefers the agent with fewest calls since login
- **WHEN** a queue with strategy `fewest_calls` has two ready agents who took 3 and 1 calls since login
- **THEN** the caller is offered to the agent with 1 call first, and a tie goes to the agent idle longest

#### Scenario: Random order is reproducible from its seed
- **WHEN** a queue with strategy `random` plans an offer
- **THEN** the candidate order is a shuffle determined by a seed recorded with the offer

#### Scenario: A higher penalty tier is used only when the lower one has nobody eligible
- **WHEN** members at penalty 0 are all not ready and a member at penalty 1 is ready
- **THEN** the caller is offered to the penalty-1 member, and when a penalty-0 member becomes ready the next caller is offered to them first

#### Scenario: A higher-priority caller is offered first
- **WHEN** a caller with priority 5 joins a queue in which a priority-0 caller has waited longer
- **THEN** the priority-5 caller is offered first

#### Scenario: An agent already on a call is not offered
- **WHEN** a ready agent's extension is in another call and the queue does not ring agents in use
- **THEN** the agent is skipped for that offer

#### Scenario: A caller who hangs up while an agent rings is recorded as abandoned
- **WHEN** a waiting caller hangs up while an offer is ringing an agent
- **THEN** the agent's leg stops, the agent is ready and not counted as missed, and the entry ends `abandoned` with an `ABANDON` event

#### Scenario: An agent who answers after the caller left is released
- **WHEN** an agent answers an offer whose caller has already gone
- **THEN** the agent's leg is hung up, the agent is ready again, and no call is connected

### Requirement: A waiting caller hears their position and, when it can be estimated, the expected wait

The system SHALL announce a waiting caller's position (1-based, by
priority then waiting time) the configured number of seconds after
joining (default 15) and again at the configured interval (default 60; 0
means once), as position, expected wait or both as configured. The
expected wait SHALL be spoken only when at least five recent completed
calls and at least one staffed agent exist, rounded up to whole minutes,
"less than a minute" or "more than 30 minutes". Music SHALL resume after
each announcement, and no two announcements SHALL start within 10
seconds.

#### Scenario: The first announcement comes after the configured delay
- **WHEN** a caller has waited 15 seconds in a queue that announces position and expected wait
- **THEN** the caller hears their position and then the expected wait, and music resumes

#### Scenario: An unknown expected wait is not spoken
- **WHEN** fewer than five recent completed calls exist for the queue
- **THEN** only the position is announced (or "please continue to hold" when only the expected wait is configured)

#### Scenario: The expected wait follows the recent handling time
- **WHEN** a caller is third, the recent average handling time is 120 seconds and two agents are staffed
- **THEN** the announced expected wait is about 3 minutes

### Requirement: No caller waits in a queue without a defined end

The system SHALL apply, in this order: a full queue at join (the full
destination, or busy when none is set); a queue with nobody logged in at
join (the no-agents destination, or the overflow destination when none
is set); the maximum wait reached while waiting (the overflow
destination, letting a ringing offer finish first); and nobody logged in
for the grace period while waiting (the no-agents destination, or the
overflow destination). A caller who leaves a queue this way SHALL
continue at that destination as a flow's `goto` would, and the entry
SHALL end `overflowed` with the reason recorded.

#### Scenario: The maximum wait sends the caller to the overflow destination
- **WHEN** a caller has waited the queue's maximum wait with no agent answering
- **THEN** the caller leaves the queue and reaches the overflow destination, and an `EXITWITHTIMEOUT` event is recorded

#### Scenario: A queue with nobody logged in refuses to hold the caller
- **WHEN** a caller enters a queue that joins only when staffed and no member is logged in
- **THEN** the caller goes straight to the no-agents destination (or the overflow destination), and a `JOINEMPTY` event is recorded

#### Scenario: Every agent logging out moves waiting callers after the grace period
- **WHEN** the last logged-in member logs out while a caller waits in a queue that leaves when unstaffed
- **THEN** after the grace period the caller reaches the no-agents destination, and an `EXITEMPTY` event is recorded

#### Scenario: A full queue with no full destination gives busy
- **WHEN** a caller enters a queue whose waiting count has reached its maximum and no full destination is set
- **THEN** the caller is refused as busy (SIP 486 before answer, or busy tone then hang-up after answer), and a `FULL` event is recorded

#### Scenario: A loop of queue destinations is cut
- **WHEN** a caller has already been moved between queues five times
- **THEN** the next join is refused and the call ends with a stated reason instead of looping

### Requirement: Queue dispatch survives instance loss without double offers

The system SHALL let exactly one instance dispatch a queue at a time,
SHALL hand the queue to another instance when the holder's database
session ends, and on taking over SHALL close entries whose calls no
longer exist and release their agents. While the database is unavailable,
callers already waiting SHALL keep their music, and no new offer SHALL be
made.

#### Scenario: Only one dispatcher holds a queue
- **WHEN** two instances try to dispatch the same queue
- **THEN** one holds it, and the other takes over within 30 seconds of the holder's session ending

#### Scenario: Entries of calls that ended during a restart are closed
- **WHEN** the application restarts while one caller waits and another is connected to an agent
- **THEN** after the restart both entries are closed with the reason `lost`, the agents are released or in wrap-up, and no offer leg is left behind

#### Scenario: A database outage does not drop waiting callers
- **WHEN** the database is unavailable for 20 seconds while a caller waits
- **THEN** the caller keeps hearing music, no offer is made, and an offer follows within 2 seconds of the database returning when an agent is ready

### Requirement: Queue and agent activity is recorded append-only

The system SHALL append one queue event (join, offer, no answer,
connect, completion, abandon, each overflow reason, agent login, logout,
pause, ready, wrap-up and reservation expiry) in the same transaction as
each entry or agent change, and SHALL NOT let the application update or
delete a recorded event.

#### Scenario: A connected call leaves its trail
- **WHEN** a caller joins, is offered, is connected and the call completes
- **THEN** `ENTERQUEUE`, `OFFER`, `CONNECT` and a completion event are recorded with the waiting and talk times

#### Scenario: Recorded events cannot be changed
- **WHEN** the application's database role tries to update or delete a queue event
- **THEN** the database refuses it

### Requirement: Queue status is readable by permitted roles

The system SHALL return, for queues the caller may read, a snapshot of
how many callers wait, the longest wait, agents by state and each
waiting entry's position and wait, with no engine identifier. The
console SHALL show it on the Queues screen and say how old it is.

#### Scenario: A supervisor reads a queue's status
- **WHEN** a supervisor asks for the status of a queue with two callers waiting and one agent ready
- **THEN** the response shows two waiting with their positions and waits, and one agent ready

#### Scenario: An agent cannot read queue status
- **WHEN** an agent asks for a queue's status
- **THEN** the request is refused as not permitted

### Requirement: Queues and agent state are managed in the console by role

The console SHALL let a tenant administrator create and edit queues,
members and reason codes, and choose a queue as a flow destination; SHALL
let a supervisor read queues and their status; and SHALL give an agent an
Agent page with their state, reasons, a pending badge and a wrap-up
countdown. An action the role does not permit SHALL NOT be offered.
Refusals SHALL show inside the open dialog in plain words, and no screen
SHALL show an engine identifier or a sound file name.

#### Scenario: An administrator builds a queue in the console
- **WHEN** an administrator creates a queue with two members and an overflow destination, and chooses it for a menu option
- **THEN** the queue, its members and the flow destination are saved through the public API and shown as saved

#### Scenario: A refused queue save stays in the dialog
- **WHEN** an administrator saves a queue that overflows to itself
- **THEN** the dialog stays open with the input kept and the refusal shown in plain words

#### Scenario: An agent changes state from the Agent page
- **WHEN** an agent logs in, chooses not ready with the reason Lunch, then ready
- **THEN** the page shows each state as the server returned it, and a pending badge appears when not ready is chosen during a call

#### Scenario: Queue configuration is not offered to agents
- **WHEN** an agent opens the console
- **THEN** the Queues screen and queue editing are not offered, and the Agent page is
