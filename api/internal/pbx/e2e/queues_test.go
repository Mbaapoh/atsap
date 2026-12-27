//go:build e2e

// pbx-queues slice 1 (design D1, D9; LLD-03 §3.1.1), on the running app and
// live Asterisk: an agent logs in at an extension that a phone has
// registered, changes state through the public API, and goes
// NotReady(offline) when the phone stays unregistered past the grace.
//
// The slice-1 phone is a Go UAS on a spare host port (5092), never the
// owner's baresip phones on 5070/5071: the extension is created by the
// test. The slice-3 tests further down DO use 5070/5071 by default (see
// the note there): they need the owner's consent.
package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const agentUASPort = 5092

type agentView struct {
	State           string `json:"state"`
	ReasonCode      string `json:"reasonCode"`
	ExtensionNumber string `json:"extensionNumber"`
	Version         string `json:"version"`
}

// agentRig is a tenant whose operator owns one registered extension.
type agentRig struct {
	*rig
	ext    extension
	secret string
	phone  *agent
}

func newAgentRig(t *testing.T) *agentRig {
	t.Helper()
	r := newRig(t)
	p := &agentRig{rig: r}
	t.Cleanup(func() {
		_ = r.pool.WithTenant(context.Background(), r.tenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, stmt := range []string{
				`DELETE FROM queues WHERE tenant_id = $1`,
				`DELETE FROM agents WHERE tenant_id = $1`,
				`DELETE FROM agent_reason_codes WHERE tenant_id = $1`,
				`DELETE FROM tenant_agent_settings WHERE tenant_id = $1`,
			} {
				if _, err := tx.Exec(ctx, stmt, r.tenant.String()); err != nil {
					return err
				}
			}
			return nil
		})
	})
	p.ext, p.secret = r.createExtension(t, uniqueNumber())
	p.phone = startAgent(t, hostAddr(t), agentUASPort, p.ext.AuthUsername)
	registerAgent(t, p.phone, p.ext.AuthUsername, p.secret)
	require.Eventually(t, func() bool { return r.registrationStatus(t, p.ext.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		5*time.Second, 200*time.Millisecond, "the phone registers before the agent logs in")

	var principal string
	require.NoError(t, r.pool.WithTenant(context.Background(), r.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM principals WHERE tenant_id = $1 LIMIT 1`, r.tenant.String()).Scan(&principal)
	}))
	r.call(t, "PbxService/AssignExtension", r.token, map[string]any{
		"tenantId": r.tenant.String(), "extensionId": p.ext.ExtensionID, "principalId": principal,
	}, nil, http.StatusOK)
	// Queue membership (task 2.3) creates the agent profile: login needs it.
	var created struct {
		Queue struct {
			QueueID string `json:"queueId"`
		} `json:"queue"`
	}
	r.call(t, "PbxService/CreateQueue", r.token, map[string]any{
		"tenantId": r.tenant.String(),
		"settings": map[string]any{
			"name": "E2E agents " + uniqueNumber(), "strategy": "QUEUE_STRATEGY_LONGEST_IDLE",
			"ringSeconds": 15, "retrySeconds": 5, "autopauseAfterMissed": 2, "wrapupSeconds": 15,
			"maxWaitSeconds": 600, "maxWaiting": 50, "joinWhen": "QUEUE_JOIN_WHEN_STAFFED",
			"leaveWhen": "QUEUE_LEAVE_WHEN_UNSTAFFED", "leaveGraceSeconds": 30,
			"overflowDestination": map[string]any{"kind": "hangup"}, "announceMode": "QUEUE_ANNOUNCE_MODE_BOTH",
			"announceFirstSeconds": 15, "announceEverySeconds": 60, "slThresholdSeconds": 20,
			"shortAbandonSeconds": 5, "enabled": true,
		},
	}, &created, http.StatusOK)
	r.call(t, "PbxService/AddQueueMember", r.token, map[string]any{
		"tenantId": r.tenant.String(), "queueId": created.Queue.QueueID, "principalId": principal,
		"position": 1, "enabled": true,
	}, nil, http.StatusOK)
	r.call(t, "PbxService/UpsertReasonCode", r.token, map[string]any{
		"tenantId": r.tenant.String(), "code": "LUNCH", "label": "Lunch",
	}, nil, http.StatusOK)
	return p
}

func (p *agentRig) rpc(t *testing.T, procedure string, body map[string]any) agentView {
	t.Helper()
	body["tenantId"] = p.tenant.String()
	var out struct {
		Agent agentView `json:"agent"`
	}
	p.call(t, "PbxService/"+procedure, p.token, body, &out, http.StatusOK)
	return out.Agent
}

// Scenarios (pbx-queues/agents): "Logging in makes the agent ready" (the
// tenant's login state is NotReady by default, so the agent goes ready on
// request), "Not ready needs a reason from the list" and logout.
func TestAgents_LoginReadyNotReadyLogoutOverAPI(t *testing.T) {
	p := newAgentRig(t)

	a := p.rpc(t, "LoginAgent", map[string]any{"extensionId": p.ext.ExtensionID})
	assert.Equal(t, p.ext.Number, a.ExtensionNumber, "the agent names its extension by number")
	assert.Contains(t, []string{"AGENT_STATE_NOT_READY", "AGENT_STATE_READY"}, a.State, "login lands in the tenant's login state")

	a = p.rpc(t, "SetAgentState", map[string]any{"state": "AGENT_STATE_NOT_READY", "reasonCode": "LUNCH"})
	assert.Equal(t, "AGENT_STATE_NOT_READY", a.State)
	assert.Equal(t, "LUNCH", a.ReasonCode)

	a = p.rpc(t, "SetAgentState", map[string]any{"state": "AGENT_STATE_READY"})
	assert.Equal(t, "AGENT_STATE_READY", a.State)
	assert.Empty(t, a.ReasonCode)

	mine := p.rpc(t, "GetMyAgent", map[string]any{})
	assert.Equal(t, "AGENT_STATE_READY", mine.State, "GetMyAgent reads what was set")

	a = p.rpc(t, "LogoutAgent", map[string]any{})
	assert.Equal(t, "AGENT_STATE_LOGGED_OUT", a.State)
	assert.Empty(t, a.ExtensionNumber)
}

// Scenario (pbx-queues/agents): "A device that stays offline makes the
// agent not ready". The phone unregisters; after the 60 s default grace
// the sweeper sets NotReady(offline). A phone registering again does not
// restore ready.
func TestAgents_UnregisteredSixtySecondsIsNotReadyOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the 60 s offline grace")
	}
	p := newAgentRig(t)
	p.rpc(t, "LoginAgent", map[string]any{"extensionId": p.ext.ExtensionID})
	a := p.rpc(t, "SetAgentState", map[string]any{"state": "AGENT_STATE_READY"})
	require.Equal(t, "AGENT_STATE_READY", a.State)

	registerAgentExpires(t, p.phone, p.ext.AuthUsername, p.secret, "0")
	require.Eventually(t, func() bool { return p.registrationStatus(t, p.ext.ExtensionID) != "REGISTRATION_STATUS_REGISTERED" },
		10*time.Second, 200*time.Millisecond, "the phone is unregistered")
	started := time.Now()

	time.Sleep(40 * time.Second)
	assert.Equal(t, "AGENT_STATE_READY", p.rpc(t, "GetMyAgent", map[string]any{}).State, "still ready inside the grace")

	require.Eventually(t, func() bool { return p.rpc(t, "GetMyAgent", map[string]any{}).State == "AGENT_STATE_NOT_READY" },
		90*time.Second, 2*time.Second, "the agent goes not ready after the grace")
	a = p.rpc(t, "GetMyAgent", map[string]any{})
	assert.Equal(t, "offline", a.ReasonCode)
	assert.GreaterOrEqual(t, time.Since(started), 55*time.Second, "not before the grace")

	registerAgent(t, p.phone, p.ext.AuthUsername, p.secret)
	require.Eventually(t, func() bool { return p.registrationStatus(t, p.ext.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		5*time.Second, 200*time.Millisecond)
	time.Sleep(5 * time.Second)
	assert.Equal(t, "AGENT_STATE_NOT_READY", p.rpc(t, "GetMyAgent", map[string]any{}).State, "registering again does not restore ready")
}

// --- slice 3: a caller waits on music and reaches an agent (task 3.7) ----
//
// A carrier call (a container on the engine network, the flowRig pattern
// of ivr_test.go, so the caller needs no host port) reaches a flow whose
// node enters a queue. The agents are Go UASes on host UDP ports 5070 and
// 5071, each registered as its own API-created extension: THESE ARE THE
// OWNER'S baresip PHONE PORTS (1001/1002). Running these tests needs the
// owner's consent, the phones stopped first and restarted after, and the
// rig lock (COLLABORATION.md §5). E2E_AGENT_A_PORT and E2E_AGENT_B_PORT
// move the agents to other ports.
//
// The app-restart and Postgres-stop scenarios disturb the whole rig, so
// they also need E2E_DISRUPTIVE=1.

// queueAgentPassword is a synthetic dev-rig password (D-39).
const queueAgentPassword = "e2e-queue-agent-password-ok"

// queueAgent is a person with the AGENT role who owns one extension
// registered at a Go UAS on a host port.
type queueAgent struct {
	label     string
	principal string
	email     string
	token     string
	ext       extension
	phone     *agent
}

// queueRig is a tenant with a containerised carrier, a flow DID, two
// agents and one queue whose members they are.
type queueRig struct {
	*flowRig
	a, b    *queueAgent
	queueID string
}

// queueSettings returns the queue settings the slice-3 tests start from;
// overrides replace single fields.
func queueSettings(name, strategy string, overrides map[string]any) map[string]any {
	s := map[string]any{
		"name": name, "strategy": strategy,
		"ringSeconds": 15, "retrySeconds": 0, "autopauseAfterMissed": 2, "wrapupSeconds": 0,
		"maxWaitSeconds": 600, "maxWaiting": 50, "joinWhen": "QUEUE_JOIN_WHEN_ALWAYS",
		"leaveWhen": "QUEUE_LEAVE_WHEN_NEVER", "leaveGraceSeconds": 30,
		"overflowDestination": map[string]any{"kind": "hangup"}, "announceMode": "QUEUE_ANNOUNCE_MODE_NONE",
		"announceFirstSeconds": 15, "announceEverySeconds": 60, "slThresholdSeconds": 20,
		"shortAbandonSeconds": 5, "enabled": true,
	}
	for k, v := range overrides {
		s[k] = v
	}
	return s
}

// newQueueRig builds the tenant, the carrier and its trunk, agents A
// (position 1) and B (position 2), and a queue with strategy and the
// given setting overrides. Nobody is logged in yet and no flow exists.
func newQueueRig(t *testing.T, strategy string, overrides map[string]any) *queueRig {
	t.Helper()
	r := newRig(t)
	carrier := startNamedCarrier(t)
	p := &queueRig{flowRig: &flowRig{rig: r, carrier: carrier,
		number: fmt.Sprintf("+4420756%05d", rand.Intn(100_000))}} // fixture naming, not security
	r.call(t, "PbxService/CreateTrunk", r.token, map[string]any{
		"tenantId": r.tenant.String(), "name": "Queue carrier", "host": "sip.queue-carrier.invalid", "port": 5060,
		"channelLimit": 8, "inboundAddresses": []string{carrier.addr},
	}, nil, http.StatusOK)

	var agents []*queueAgent
	// Registered after newRig's cleanups, so it runs first (LIFO): end every
	// call, remove what references the agents and the extensions, release
	// the extensions and trunk through the API (their engine projection),
	// then remove the agents' people.
	t.Cleanup(func() {
		ctx := context.Background()
		p.hangupEngineCalls(t)
		if !assert.Eventually(t, func() bool { return p.liveCalls(t) == 0 }, 15*time.Second, 200*time.Millisecond) {
			t.Errorf("cleanup left %d calls up for tenant %s", p.liveCalls(t), r.tenant)
		}
		if err := r.pool.WithTenant(ctx, r.tenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, stmt := range []string{
				`DELETE FROM ivr_flows WHERE tenant_id = $1`,
				`DELETE FROM queues WHERE tenant_id = $1`,
				`DELETE FROM agents WHERE tenant_id = $1`,
				`DELETE FROM agent_reason_codes WHERE tenant_id = $1`,
				`DELETE FROM tenant_agent_settings WHERE tenant_id = $1`,
				`DELETE FROM placed_call_legs WHERE tenant_id = $1`,
			} {
				if _, err := tx.Exec(ctx, stmt, r.tenant.String()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Errorf("cleanup left queue rows behind for tenant %s: %v", r.tenant, err)
		}
		r.releaseConfiguration()
		for _, a := range agents {
			forgetFixtureUser(r.pool, r.tenant, a.email)
		}
	})

	host := hostAddr(t)
	p.a = p.addAgent(t, host, envPort(t, "E2E_AGENT_A_PORT", 5070), "a", "")
	p.b = p.addAgent(t, host, envPort(t, "E2E_AGENT_B_PORT", 5071), "b", p.a.ext.Number)
	agents = append(agents, p.a, p.b)
	// CreateFlow requires the legacy open/closed extensions; the published
	// graph replaces them, so one unregistered extension serves both and
	// no agent's phone can be rung through them.
	spare := uniqueNumber()
	for spare == p.a.ext.Number || spare == p.b.ext.Number {
		spare = uniqueNumber()
	}
	p.open, _ = r.createExtension(t, spare)
	p.closed = p.open

	var created struct {
		Queue struct {
			QueueID string `json:"queueId"`
		} `json:"queue"`
	}
	r.call(t, "PbxService/CreateQueue", r.token, map[string]any{
		"tenantId": r.tenant.String(), "settings": queueSettings("E2E queue "+uniqueNumber(), strategy, overrides),
	}, &created, http.StatusOK)
	p.queueID = created.Queue.QueueID
	for i, a := range []*queueAgent{p.a, p.b} {
		r.call(t, "PbxService/AddQueueMember", r.token, map[string]any{
			"tenantId": r.tenant.String(), "queueId": p.queueID, "principalId": a.principal,
			"position": i + 1, "enabled": true,
		}, nil, http.StatusOK)
	}
	r.call(t, "PbxService/UpsertReasonCode", r.token, map[string]any{
		"tenantId": r.tenant.String(), "code": "LUNCH", "label": "Lunch",
	}, nil, http.StatusOK)
	return p
}

// addAgent provisions a person with the AGENT role, gives them an
// extension registered at a Go UAS on port, and signs them in. avoid is a
// number the extension must not take (the other agent's).
func (p *queueRig) addAgent(t *testing.T, host string, port int, label, avoid string) *queueAgent {
	t.Helper()
	a := &queueAgent{label: label, email: fmt.Sprintf("agent-%s-%d@e2e.invalid", label, time.Now().UnixNano())}
	var created struct {
		Principal struct {
			PrincipalID string `json:"principalId"`
		} `json:"principal"`
	}
	p.call(t, "IdentityService/ProvisionPrincipal", p.token, map[string]any{
		"tenantId": p.tenant.String(), "email": a.email, "password": queueAgentPassword,
		"role": "AGENT", "displayName": "Agent " + strings.ToUpper(label),
	}, &created, http.StatusOK)
	a.principal = created.Principal.PrincipalID

	number := uniqueNumber()
	for number == avoid {
		number = uniqueNumber()
	}
	var secret string
	a.ext, secret = p.createExtension(t, number)
	a.phone = startAgent(t, host, port, a.ext.AuthUsername)
	registerAgent(t, a.phone, a.ext.AuthUsername, secret)
	require.Eventually(t, func() bool { return p.registrationStatus(t, a.ext.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		5*time.Second, 200*time.Millisecond, "agent %s's phone registers", label)
	p.call(t, "PbxService/AssignExtension", p.token, map[string]any{
		"tenantId": p.tenant.String(), "extensionId": a.ext.ExtensionID, "principalId": a.principal,
	}, nil, http.StatusOK)

	var auth struct {
		Token string `json:"token"`
	}
	p.call(t, "IdentityService/AuthenticateUser", "", map[string]any{
		"tenantId": p.tenant.String(), "username": a.email, "password": queueAgentPassword,
	}, &auth, http.StatusOK)
	require.NotEmpty(t, auth.Token)
	a.token = auth.Token
	return a
}

// agentRPC calls a PbxService agent procedure as agent a itself.
func (p *queueRig) agentRPC(t *testing.T, a *queueAgent, procedure string, body map[string]any) agentView {
	t.Helper()
	body["tenantId"] = p.tenant.String()
	var out struct {
		Agent agentView `json:"agent"`
	}
	p.call(t, "PbxService/"+procedure, a.token, body, &out, http.StatusOK)
	return out.Agent
}

// login logs a in at its extension; ready then makes it READY, otherwise
// it is left NOT_READY(LUNCH).
func (p *queueRig) login(t *testing.T, a *queueAgent, ready bool) {
	t.Helper()
	p.agentRPC(t, a, "LoginAgent", map[string]any{"extensionId": a.ext.ExtensionID})
	if ready {
		require.Equal(t, "AGENT_STATE_READY", p.agentRPC(t, a, "SetAgentState", map[string]any{"state": "AGENT_STATE_READY"}).State)
		return
	}
	require.Equal(t, "AGENT_STATE_NOT_READY",
		p.agentRPC(t, a, "SetAgentState", map[string]any{"state": "AGENT_STATE_NOT_READY", "reasonCode": "LUNCH"}).State)
}

// enterQueueFlow publishes a flow on p's DID whose entry node goes
// straight to the queue at priority.
func (p *queueRig) enterQueueFlow(t *testing.T, priority int) {
	t.Helper()
	p.publishMenuGraph(t, "To the queue", map[string]any{"entry": "q", "nodes": map[string]any{
		"q": p.gotoQueue(priority),
	}})
}

func (p *queueRig) gotoQueue(priority int) map[string]any {
	ref := fmt.Sprintf(`{"queue_id":%q,"priority":%d}`, p.queueID, priority)
	return map[string]any{"goto": map[string]any{"destination": map[string]any{"kind": "queue", "ref": ref}}}
}

// agentRow reads a's state, reason and consecutive misses from Postgres.
type agentRow struct {
	state, reason, pending string
	missed                 int
	calls                  int
}

func (p *queueRig) agentRow(t *testing.T, a *queueAgent) agentRow {
	t.Helper()
	var row agentRow
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state, coalesce(reason_code, ''), coalesce(pending_state, ''), missed_in_row, calls_since_login
			FROM agents WHERE principal_id = $1`, a.principal).Scan(&row.state, &row.reason, &row.pending, &row.missed, &row.calls)
	}))
	return row
}

// queueEntryRow is the queue's latest entry.
type queueEntryRow struct {
	id, callID, status, endReason, agent string
	priority                             int
}

// latestEntry reads the newest entry of p's queue; ok is false when there
// is none yet.
func (p *queueRig) latestEntry(t *testing.T) (queueEntryRow, bool) {
	t.Helper()
	var e queueEntryRow
	err := p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, call_id, status, coalesce(end_reason, ''), coalesce(agent_principal_id::text, ''), priority
			FROM queue_entries WHERE queue_id = $1 ORDER BY entered_at DESC, id DESC LIMIT 1`, p.queueID).
			Scan(&e.id, &e.callID, &e.status, &e.endReason, &e.agent, &e.priority)
	})
	if err != nil {
		return queueEntryRow{}, false
	}
	return e, true
}

// awaitEntry polls until the queue's newest entry not in skip satisfies want.
func (p *queueRig) awaitEntry(t *testing.T, skip map[string]bool, within time.Duration, msg string, want func(queueEntryRow) bool) queueEntryRow {
	t.Helper()
	var last queueEntryRow
	ok := assert.Eventually(t, func() bool {
		e, ok := p.latestEntry(t)
		if !ok || skip[e.id] {
			return false
		}
		last = e
		return want(e)
	}, within, 200*time.Millisecond, msg)
	require.True(t, ok, "%s (last entry: %+v)", msg, last) // last read after the wait, not before it
	return last
}

// queueEventRow is one row of an entry's or an agent's trail.
type queueEventRow struct {
	event, principal string
	data             map[string]any
}

// entryEvents reads entry's trail in order.
func (p *queueRig) entryEvents(t *testing.T, entry string) []queueEventRow {
	t.Helper()
	var out []queueEventRow
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT event, coalesce(principal_id::text, ''), data FROM queue_events
			WHERE entry_id = $1 ORDER BY occurred_at, id`, entry)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev queueEventRow
			var raw []byte
			if err := rows.Scan(&ev.event, &ev.principal, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &ev.data); err != nil {
				return err
			}
			out = append(out, ev)
		}
		return rows.Err()
	}))
	return out
}

// agentEvents reads the events naming a's principal since since.
func (p *queueRig) agentEvents(t *testing.T, a *queueAgent, since time.Time) []string {
	t.Helper()
	var out []string
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT event FROM queue_events WHERE principal_id = $1 AND occurred_at >= $2
			ORDER BY occurred_at, id`, a.principal, since)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ev string
			if err := rows.Scan(&ev); err != nil {
				return err
			}
			out = append(out, ev)
		}
		return rows.Err()
	}))
	return out
}

func eventNames(evs []queueEventRow) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.event)
	}
	return out
}

// callerRun is a carrier call running in the background: the container's
// callerScript (ivr_test.go) dials the DID, sends its digits, streams
// silence and records the audio it hears, then exits without a BYE.
type callerRun struct {
	started time.Time
	done    chan struct{}
	out     []byte
	err     error
}

// startCaller dials p's DID from the carrier container. One caller at a
// time per container: the script binds the container's 5060.
func (p *queueRig) startCaller(steps [][2]any, hold time.Duration) *callerRun {
	c := &callerRun{started: time.Now(), done: make(chan struct{})}
	if steps == nil {
		steps = [][2]any{} // the script sorts the list: JSON null would crash it
	}
	enc, _ := json.Marshal(steps)
	go func() {
		defer close(c.done)
		c.out, c.err = exec.Command("docker", "exec", p.carrier.name, "python3", "-c", callerScript, // #nosec G204 -- fixed test command
			p.number, string(enc), fmt.Sprint(hold.Seconds())).CombinedOutput()
	}()
	return c
}

// wait blocks until the caller script exits and returns the INVITE's final
// status line and the audio bursts heard.
func (c *callerRun) wait(t *testing.T) (status string, heard []audioBurst) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(3 * time.Minute):
		t.Fatal("the caller script did not exit")
	}
	require.NoError(t, c.err, "the caller script: %s", c.out)
	for _, line := range strings.Split(strings.TrimSpace(string(c.out)), "\n") {
		switch {
		case strings.HasPrefix(line, "sent "):
		case strings.HasPrefix(line, "audio "):
			var b audioBurst
			_, err := fmt.Sscanf(line, "audio %f %f", &b.start, &b.end)
			require.NoError(t, err, "audio line %q", line)
			heard = append(heard, b)
		case status == "":
			status = line
		}
	}
	return status, heard
}

// hangupCaller ends the carrier's leg at the engine, as the caller hanging
// up does: the script sends no BYE of its own.
func (p *queueRig) hangupCaller(t *testing.T) {
	t.Helper()
	for _, line := range strings.Split(engineCLI(t, "core show channels concise"), "\n") {
		f := strings.Split(strings.TrimSpace(line), "!")
		if len(f) > 12 && f[2] == p.number {
			engineCLI(t, "channel request hangup "+f[0])
		}
	}
}

// offerLegs lists the engine channels whose id is an offer leg's
// (acdo-<offer>-<n>, telephony's explicit originate id).
func offerLegs(t *testing.T) []string {
	t.Helper()
	var channels []struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusOK, ariGet(t, "/channels", &channels))
	var out []string
	for _, c := range channels {
		if strings.HasPrefix(c.ID, "acdo-") {
			out = append(out, c.ID)
		}
	}
	return out
}

// holdingBridgeChannels returns the channel ids in entry's holding bridge
// (atsa-q-<entry>), and false when the bridge does not exist.
func holdingBridgeChannels(t *testing.T, entry string) ([]string, bool) {
	t.Helper()
	var bridge struct {
		Channels []string `json:"channels"`
	}
	if ariGet(t, "/bridges/atsa-q-"+entry, &bridge) != http.StatusOK {
		return nil, false
	}
	return bridge.Channels, true
}

func invites(a *queueAgent) int { return len(a.phone.invited()) }

func requireDisruptive(t *testing.T) {
	t.Helper()
	if os.Getenv("E2E_DISRUPTIVE") != "1" {
		t.Skip("restarts the app or stops Postgres on the rig: set E2E_DISRUPTIVE=1, holding the rig lock")
	}
}

// waitAppReady polls /readyz until the app serves again.
func waitAppReady(t *testing.T, within time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		resp, err := e2eHTTP.Get(apiBase + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, within, time.Second, "the app is ready again")
}

// Scenario (call-flows, modified): "A menu option enters a queue". A
// carrier call to the flow's DID hears the menu, sends 1, and joins the
// queue at the option's priority; the caller is held in the entry's
// holding bridge, the ready agent is offered the call and answers, and
// the entry is connected to that agent.
func TestQueues_CarrierCallThroughFlowOptionJoinsQueueWithPriority(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, true)
	p.login(t, p.b, false)
	p.publishMenuGraph(t, "Menu to queue", map[string]any{"entry": "main", "nodes": map[string]any{
		"main": map[string]any{"menu": map[string]any{"prompt": "sound:hello-world", "timeoutSeconds": 15, "retries": 0,
			"options": map[string]any{"1": "q"}}},
		"q": p.gotoQueue(3),
	}})
	p.a.phone.answerDelay.Store(int64(3 * time.Second)) // ring long enough to see the holding bridge

	caller := p.startCaller([][2]any{{1.5, "1"}}, 15*time.Second)
	e := p.awaitEntry(t, nil, 15*time.Second, "the caller joins the queue", func(queueEntryRow) bool { return true })
	assert.Equal(t, 3, e.priority, "the entry takes the menu option's priority")
	assert.Equal(t, 1, p.callsTo(t, p.number), "one call is recorded to the flow DID")
	chans, ok := holdingBridgeChannels(t, e.id)
	if assert.True(t, ok, "the caller is held in the entry's holding bridge") {
		assert.NotEmpty(t, chans, "the holding bridge holds the caller")
	}

	e = p.awaitEntry(t, nil, 20*time.Second, "the agent answers and is connected", func(e queueEntryRow) bool { return e.status == "connected" })
	assert.Equal(t, p.a.principal, e.agent, "the ready agent is connected")
	assert.Equal(t, 1, invites(p.a), "agent A rang once")
	assert.Zero(t, invites(p.b), "the not-ready agent is not offered")
	assert.Equal(t, "Busy", p.agentRow(t, p.a).state)

	status, _ := caller.wait(t)
	assert.Equal(t, "SIP/2.0 200 OK", status, "the carrier's call is answered")
}

// Scenario (queues): the "hears music" part of "A waiting caller hears
// music and is offered to agents by the queue's strategy". With nobody
// ready, the caller stays in the holding bridge and hears audio (the join
// prompt, then bridge MOH) without a gap for the whole wait.
func TestQueues_CallerHearsMOHInHoldingBridge(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, false)
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 14*time.Second)
	e := p.awaitEntry(t, nil, 10*time.Second, "the caller joins", func(e queueEntryRow) bool { return e.status == "waiting" })
	time.Sleep(6 * time.Second)
	chans, ok := holdingBridgeChannels(t, e.id)
	require.True(t, ok, "the holding bridge atsa-q-<entry> exists while the caller waits")
	assert.NotEmpty(t, chans, "and holds the caller")

	status, heard := caller.wait(t)
	require.Equal(t, "SIP/2.0 200 OK", status)
	require.NotEmpty(t, heard, "the caller hears audio while waiting")
	last := heard[len(heard)-1]
	assert.GreaterOrEqual(t, last.length(), 6.0, "music plays without a gap until the caller leaves (heard %v)", heard)
	assert.Zero(t, invites(p.a), "nobody ready, nobody rung")
	e, _ = p.latestEntry(t)
	assert.Contains(t, []string{"waiting", "abandoned"}, e.status)
}

// Scenarios (queues): "Longest idle rings the agent idle longest" and "A
// connected call leaves its trail". A is ready before B: call 1 goes to
// A. B has been idle longer once A is back: call 2 goes to B. A is idle
// longer than B after that: call 3 goes to A. Call 1's trail is
// ENTERQUEUE, ..., CONNECT (with waited_ms) and COMPLETEAGENT (with
// talk_ms).
func TestQueues_LongestIdleDistributesToLongerIdleAgentFirst(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, true)
	time.Sleep(2 * time.Second)
	p.login(t, p.b, true)
	p.enterQueueFlow(t, 0)

	seen := map[string]bool{}
	var firstEntry string
	for i, want := range []*queueAgent{p.a, p.b, p.a} {
		other := p.b
		if want == p.b {
			other = p.a
		}
		wantInvites, otherInvites := invites(want)+1, invites(other)
		caller := p.startCaller(nil, 12*time.Second)
		e := p.awaitEntry(t, seen, 20*time.Second, fmt.Sprintf("call %d is connected", i+1),
			func(e queueEntryRow) bool { return e.status == "connected" })
		seen[e.id] = true
		if i == 0 {
			firstEntry = e.id
		}
		assert.Equal(t, want.principal, e.agent, "call %d goes to agent %s", i+1, want.label)
		assert.Equal(t, wantInvites, invites(want), "call %d rings agent %s once", i+1, want.label)
		assert.Equal(t, otherInvites, invites(other), "call %d does not ring agent %s", i+1, other.label)

		time.Sleep(time.Second) // some talk time
		want.phone.hangupAnswered(t)
		p.awaitEntry(t, nil, 10*time.Second, fmt.Sprintf("call %d completes", i+1),
			func(x queueEntryRow) bool { return x.id == e.id && x.status == "completed" })
		require.Eventually(t, func() bool { return p.agentRow(t, want).state == "Ready" }, 10*time.Second, 200*time.Millisecond,
			"agent %s is ready again (wrap-up 0)", want.label)
		status, _ := caller.wait(t)
		require.Equal(t, "SIP/2.0 200 OK", status)
	}

	trail := p.entryEvents(t, firstEntry)
	names := eventNames(trail)
	require.NotEmpty(t, names)
	assert.Equal(t, "ENTERQUEUE", names[0], "the trail starts when the caller joins: %v", names)
	assert.Equal(t, "COMPLETEAGENT", names[len(names)-1], "the agent hung up: %v", names)
	for _, ev := range trail {
		switch ev.event {
		case "CONNECT":
			assert.Equal(t, p.a.principal, ev.principal, "CONNECT names the agent")
			assert.Contains(t, ev.data, "waited_ms")
		case "COMPLETEAGENT":
			assert.Contains(t, ev.data, "talk_ms")
			assert.GreaterOrEqual(t, ev.data["talk_ms"], float64(500), "talk time covers the talk")
		}
	}
	assert.Contains(t, names, "CONNECT", "%v", names)
}

// Scenarios (queues): "Ring all rings every eligible agent and the first
// answer wins" and "A cancelled offer is not a miss". Both agents ring; A
// answers after 2 s and is connected; B's leg is stopped, B is ready again
// with no miss counted and no RINGNOANSWER or AGENT_PAUSE of its own.
func TestQueues_RingAllSiblingStopsWithoutMiss(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_RING_ALL", nil)
	p.login(t, p.a, true)
	p.login(t, p.b, true)
	p.a.phone.answerDelay.Store(int64(2 * time.Second))
	p.b.phone.ringOnly.Store(true)
	p.enterQueueFlow(t, 0)
	since := time.Now()

	caller := p.startCaller(nil, 15*time.Second)
	e := p.awaitEntry(t, nil, 20*time.Second, "the first answer is connected", func(e queueEntryRow) bool { return e.status == "connected" })
	assert.Equal(t, p.a.principal, e.agent, "A answered first and wins")
	assert.Equal(t, 1, invites(p.a), "A rang")
	assert.Equal(t, 1, invites(p.b), "B rang at the same time")

	require.Eventually(t, func() bool { return p.agentRow(t, p.b).state == "Ready" }, 10*time.Second, 200*time.Millisecond,
		"the sibling is ready again")
	b := p.agentRow(t, p.b)
	assert.Zero(t, b.missed, "a sibling stopped by another answer is not a miss")
	require.Eventually(t, func() bool { return len(offerLegs(t)) <= 1 }, 10*time.Second, 200*time.Millisecond,
		"the sibling's leg is stopped; only the winner's is up")
	evs := p.agentEvents(t, p.b, since)
	assert.NotContains(t, evs, "RINGNOANSWER", "no miss recorded for B: %v", evs)
	assert.NotContains(t, evs, "AGENT_PAUSE", "B is not paused: %v", evs)

	status, _ := caller.wait(t)
	require.Equal(t, "SIP/2.0 200 OK", status)
}

// Scenarios (queues): "Two missed offers pause the agent" and the call
// then goes to the other agent. Linear with A first and retry 0: A is
// offered, rings out (5 s), is offered again, rings out, and is paused
// NOT_READY("missed"); the call then rings B, who answers.
func TestQueues_TwoMissesPauseAgentAndCallGoesToOther(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LINEAR", map[string]any{"ringSeconds": 5, "retrySeconds": 0, "autopauseAfterMissed": 2})
	p.login(t, p.a, true)
	p.login(t, p.b, true)
	p.a.phone.ringOnly.Store(true)
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 40*time.Second)
	e := p.awaitEntry(t, nil, 40*time.Second, "the call reaches B after A's two misses",
		func(e queueEntryRow) bool { return e.status == "connected" })
	assert.Equal(t, p.b.principal, e.agent, "the call goes to the other agent")
	assert.Equal(t, 2, invites(p.a), "A was offered twice")
	assert.Equal(t, 1, invites(p.b), "B was offered once")

	a := p.agentRow(t, p.a)
	assert.Equal(t, "NotReady", a.state, "two misses pause A")
	assert.Equal(t, "missed", a.reason)
	assert.Equal(t, "missed", p.agentRPC(t, p.a, "GetMyAgent", map[string]any{}).ReasonCode, "the agent sees why")
	names := eventNames(p.entryEvents(t, e.id))
	assert.GreaterOrEqual(t, countOf(names, "RINGNOANSWER"), 2, "each miss returns the entry to waiting: %v", names)

	p.b.phone.hangupAnswered(t)
	_, _ = caller.wait(t)
}

func countOf(xs []string, x string) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

// Scenario (queues): "A caller who hangs up while an agent rings is
// recorded as abandoned". A rings (no answer); the caller hangs up; the
// entry is abandoned with ABANDON, A's leg is stopped, and A is ready
// again without a miss.
func TestQueues_CallerHangsUpWhileRingingIsAbandoned(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", map[string]any{"ringSeconds": 30})
	p.login(t, p.a, true)
	p.login(t, p.b, false)
	p.a.phone.ringOnly.Store(true)
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 20*time.Second)
	e := p.awaitEntry(t, nil, 20*time.Second, "A is offered the call", func(e queueEntryRow) bool { return e.status == "offered" })
	require.Eventually(t, func() bool { return invites(p.a) == 1 }, 5*time.Second, 100*time.Millisecond, "A rings")
	assert.Equal(t, "Reserved", p.agentRow(t, p.a).state)

	p.hangupCaller(t)
	e = p.awaitEntry(t, nil, 10*time.Second, "the entry is abandoned", func(x queueEntryRow) bool { return x.id == e.id && x.status == "abandoned" })
	assert.NotEqual(t, "lost", e.endReason, "a caller hang-up is not a lost entry")
	assert.Contains(t, eventNames(p.entryEvents(t, e.id)), "ABANDON")
	require.Eventually(t, func() bool { return len(offerLegs(t)) == 0 }, 10*time.Second, 200*time.Millisecond, "A's leg is stopped")
	require.Eventually(t, func() bool { return p.agentRow(t, p.a).state == "Ready" }, 10*time.Second, 200*time.Millisecond)
	assert.Zero(t, p.agentRow(t, p.a).missed, "a caller leaving is not the agent's miss")
	_, _ = caller.wait(t)
}

// Scenario (agents): "Logout during a call is pending" on a real queue
// call: A is connected, asks to log out, gets pending LOGGED_OUT and the
// call stays up; when A hangs up (wrap-up 0) A is logged out.
func TestQueues_LogoutDuringQueueCallIsPendingAndCallContinues(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, true)
	p.login(t, p.b, false)
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 15*time.Second)
	e := p.awaitEntry(t, nil, 20*time.Second, "A is connected", func(e queueEntryRow) bool { return e.status == "connected" })
	v := p.agentRPC(t, p.a, "LogoutAgent", map[string]any{})
	assert.Equal(t, "AGENT_STATE_BUSY", v.State, "the call continues")
	row := p.agentRow(t, p.a)
	assert.Equal(t, "LoggedOut", row.pending, "logout waits for the call to end")
	time.Sleep(2 * time.Second)
	cur, _ := p.latestEntry(t)
	assert.Equal(t, "connected", cur.status, "the queue call is still connected")

	p.a.phone.hangupAnswered(t)
	p.awaitEntry(t, nil, 10*time.Second, "the call completes", func(x queueEntryRow) bool { return x.id == e.id && x.status == "completed" })
	require.Eventually(t, func() bool { return p.agentRow(t, p.a).state == "LoggedOut" }, 10*time.Second, 200*time.Millisecond,
		"the pending logout applies after the call")
	_, _ = caller.wait(t)
}

// Scenario (queues): "Entries of calls that ended during a restart are
// closed". A rings (no answer) when the app restarts. FL-04 ends the call;
// the dispatcher that acquires the queue after the restart closes the
// entry abandoned with end_reason lost, releases A, and no offer leg is
// left in the engine.
func TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft(t *testing.T) {
	requireDisruptive(t)
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", map[string]any{"ringSeconds": 60})
	p.login(t, p.a, true)
	p.login(t, p.b, false)
	p.a.phone.ringOnly.Store(true)
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 30*time.Second)
	e := p.awaitEntry(t, nil, 20*time.Second, "A is offered the call", func(e queueEntryRow) bool { return e.status == "offered" })
	require.NotEmpty(t, offerLegs(t), "A's offer leg is up")

	out, err := exec.Command("docker", "restart", appContainer()).CombinedOutput() // #nosec G204 -- fixed test command
	require.NoError(t, err, "restart the app: %s", out)
	waitAppReady(t, 90*time.Second)

	e = p.awaitEntry(t, nil, 60*time.Second, "recovery closes the entry lost",
		func(x queueEntryRow) bool { return x.id == e.id && x.status == "abandoned" && x.endReason == "lost" })
	assert.Contains(t, eventNames(p.entryEvents(t, e.id)), "ABANDON")
	require.Eventually(t, func() bool { return len(offerLegs(t)) == 0 }, 30*time.Second, 500*time.Millisecond,
		"no acdo- offer leg is left in the engine")
	require.Eventually(t, func() bool { return p.agentRow(t, p.a).state != "Reserved" }, 30*time.Second, 500*time.Millisecond,
		"A's reservation is released")
	require.Eventually(t, func() bool { return !p.callerLegUp(t) }, 30*time.Second, 500*time.Millisecond,
		"the startup sweep hangs up the caller's leg too")
	_, _ = caller.wait(t)
	p.closeCallsLeftByRestart(t)
}

// callerLegUp reports whether the engine still has a channel dialled to
// p's DID (concise list field 2 is the extension).
func (p *queueRig) callerLegUp(t *testing.T) bool {
	t.Helper()
	for _, line := range strings.Split(engineCLI(t, "core show channels concise"), "\n") {
		if f := strings.Split(strings.TrimSpace(line), "!"); len(f) > 2 && f[2] == p.number {
			return true
		}
	}
	return false
}

// closeCallsLeftByRestart ends the tenant's calls rows that the restarted
// process left open. That is the recorded gap, not this scenario: design.md
// "Corrected during apply (task 3.7 gate)" says telephony's calls rows are
// not closed with app_restart on any loss today and leaves it to FL-04 /
// LLD-01 §22 (coverage.md "Gaps"). The engine side, which this scenario
// proves, is asserted above; without this the shared cleanup's
// "no call left up" check could never pass after a restart.
func (p *queueRig) closeCallsLeftByRestart(t *testing.T) {
	t.Helper()
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE calls SET state = 'Terminated', ended_at = now(), termination_reason = 'e2e: open after app restart (gap)'
			WHERE state <> 'Terminated'`)
		return err
	}))
}

// Scenario (queues): "A database outage does not drop waiting callers".
// A caller waits with nobody ready; Postgres stops for 20 s. The caller
// stays in the holding bridge and keeps hearing music, and nobody is
// offered the call. Once Postgres is back and A goes ready, the call is
// offered and connected.
func TestQueues_PostgresStoppedTwentySecondsKeepsMOHThenOffers(t *testing.T) {
	requireDisruptive(t)
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, false)
	p.login(t, p.b, false)
	p.enterQueueFlow(t, 0)
	pg := os.Getenv("POSTGRES_CONTAINER")
	if pg == "" {
		pg = "deploy-postgres-1"
	}

	caller := p.startCaller(nil, 90*time.Second)
	e := p.awaitEntry(t, nil, 15*time.Second, "the caller waits", func(e queueEntryRow) bool { return e.status == "waiting" })
	time.Sleep(5 * time.Second) // past the join prompt, into MOH

	stopAt := time.Since(caller.started).Seconds()
	out, err := exec.Command("docker", "stop", pg).CombinedOutput() // #nosec G204 -- fixed test command
	require.NoError(t, err, "stop Postgres: %s", out)
	restarted := false
	t.Cleanup(func() {
		if !restarted {
			_ = exec.Command("docker", "start", pg).Run() // #nosec G204 -- fixed test command
		}
	})
	time.Sleep(10 * time.Second)
	chans, ok := holdingBridgeChannels(t, e.id)
	assert.True(t, ok, "the holding bridge survives the outage")
	assert.NotEmpty(t, chans, "with the caller in it")
	time.Sleep(10 * time.Second)
	assert.Zero(t, invites(p.a)+invites(p.b), "no offer while the database is down")
	startAt := time.Since(caller.started).Seconds()
	out, err = exec.Command("docker", "start", pg).CombinedOutput() // #nosec G204 -- fixed test command
	require.NoError(t, err, "start Postgres: %s", out)
	restarted = true

	waitAppReady(t, 60*time.Second)
	require.Eventually(t, func() bool {
		resp := p.agentRPCStatus(t, p.a, "SetAgentState", map[string]any{"state": "AGENT_STATE_READY"})
		return resp == http.StatusOK
	}, 60*time.Second, time.Second, "A can go ready once the database is back")
	e = p.awaitEntry(t, nil, 60*time.Second, "the call is offered and connected after the outage",
		func(x queueEntryRow) bool { return x.id == e.id && x.status == "connected" })
	assert.Equal(t, p.a.principal, e.agent)

	p.a.phone.hangupAnswered(t)
	status, heard := caller.wait(t)
	require.Equal(t, "SIP/2.0 200 OK", status)
	covered := false
	for _, b := range heard {
		if b.start <= stopAt && b.end >= startAt-2 {
			covered = true
		}
	}
	assert.True(t, covered, "music plays without a gap through the outage %.1f-%.1f s (heard %v)", stopAt, startAt, heard)
}

// agentRPCStatus is agentRPC that returns the HTTP status instead of
// asserting it (the app may still be reconnecting).
func (p *queueRig) agentRPCStatus(t *testing.T, a *queueAgent, procedure string, body map[string]any) int {
	t.Helper()
	body["tenantId"] = p.tenant.String()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, apiBase+"/atsapbx.v1.PbxService/"+procedure, strings.NewReader(string(payload)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := e2eHTTP.Do(req)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// extensionDestination is a queue destination that rings extension id.
func extensionDestination(id string) map[string]any {
	return map[string]any{"kind": "extension", "ref": id}
}

// Scenario (queues): "The maximum wait sends the caller to the overflow
// destination". max_wait_seconds is 30 and nobody is ready; the caller is
// still held at 20 s and, once 30 s have passed, is sent to the overflow
// extension (B's phone rings and answers); the entry is closed
// overflowed with max_wait and EXITWITHTIMEOUT.
func TestQueues_MaxWaitThirtySecondsReachesOverflowExtension(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, false)
	p.updateQueue(t, map[string]any{"maxWaitSeconds": 30, "overflowDestination": extensionDestination(p.b.ext.ExtensionID)})
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 50*time.Second)
	e := p.awaitEntry(t, nil, 15*time.Second, "the caller waits", func(e queueEntryRow) bool { return e.status == "waiting" })
	time.Sleep(max(0, 20*time.Second-time.Since(caller.started)))
	cur, _ := p.latestEntry(t)
	assert.Equal(t, "waiting", cur.status, "the caller is still held before the maximum wait")
	assert.Zero(t, invites(p.b), "the overflow extension is not rung early")

	e = p.awaitEntry(t, nil, 25*time.Second, "the maximum wait closes the entry", func(x queueEntryRow) bool { return x.id == e.id && x.status == "overflowed" })
	assert.GreaterOrEqual(t, time.Since(caller.started).Seconds(), 28.0, "not before the 30 s maximum wait")
	assert.Equal(t, "max_wait", e.endReason)
	assert.Contains(t, eventNames(p.entryEvents(t, e.id)), "EXITWITHTIMEOUT")
	require.Eventually(t, func() bool { return invites(p.b) == 1 }, 10*time.Second, 200*time.Millisecond, "the caller reaches the overflow extension")
	assert.Zero(t, invites(p.a), "the logged-in agent was never offered the call")
	_, _ = caller.wait(t)
}

// Scenario (queues): "Every agent logging out moves waiting callers after
// the grace period". leave_when is unstaffed with a 30 s grace. A is
// logged in, not ready; the caller waits; A logs out. The caller is still
// held 15 s later and, 30 s after the logout, reaches the no-agents
// destination (A's extension, now free to ring).
func TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", nil)
	p.login(t, p.a, false)
	p.updateQueue(t, map[string]any{"leaveWhen": "QUEUE_LEAVE_WHEN_UNSTAFFED", "leaveGraceSeconds": 30,
		"noAgentsDestination": extensionDestination(p.a.ext.ExtensionID)})
	p.enterQueueFlow(t, 0)

	caller := p.startCaller(nil, 60*time.Second)
	e := p.awaitEntry(t, nil, 15*time.Second, "the caller waits", func(e queueEntryRow) bool { return e.status == "waiting" })
	p.agentRPC(t, p.a, "LogoutAgent", map[string]any{})
	loggedOut := time.Now()
	require.Equal(t, "LoggedOut", p.agentRow(t, p.a).state)

	time.Sleep(15 * time.Second)
	cur, _ := p.latestEntry(t)
	assert.Equal(t, "waiting", cur.status, "the grace period holds the caller")
	assert.Zero(t, invites(p.a), "the no-agents destination is not rung during the grace")

	e = p.awaitEntry(t, nil, 30*time.Second, "the empty queue closes the entry after the grace",
		func(x queueEntryRow) bool { return x.id == e.id && x.status == "overflowed" })
	assert.GreaterOrEqual(t, time.Since(loggedOut).Seconds(), 28.0, "not before the 30 s grace")
	assert.Equal(t, "leave_empty", e.endReason)
	assert.Contains(t, eventNames(p.entryEvents(t, e.id)), "EXITEMPTY")
	require.Eventually(t, func() bool { return invites(p.a) == 1 }, 10*time.Second, 200*time.Millisecond, "the caller reaches the no-agents destination")
	_, _ = caller.wait(t)
}

// Scenario (queues): "A full queue with no full destination gives busy".
// max_waiting is 1 and A rings (no answer): the ringing caller still holds
// the place (waiting plus offered), so a second carrier call to the DID
// gets 486 at the carrier, the first caller keeps ringing the agent, and
// no second entry is made.
func TestQueues_MaxWaitingOneSecondCallGets486AtCarrier(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", map[string]any{"maxWaiting": 1, "ringSeconds": 60})
	p.login(t, p.a, true)
	p.a.phone.ringOnly.Store(true)
	p.enterQueueFlow(t, 0)

	first := p.startCaller(nil, 30*time.Second)
	e := p.awaitEntry(t, nil, 20*time.Second, "A is offered the first call", func(e queueEntryRow) bool { return e.status == "offered" })

	status := p.carrier.dial(t, p.number)
	assert.Equal(t, "SIP/2.0 486 Busy Here", status, "the second caller is refused busy at the carrier")
	cur, _ := p.latestEntry(t)
	assert.Equal(t, e.id, cur.id, "the refused call made no entry")
	assert.Equal(t, "offered", cur.status, "the first caller keeps its place")
	assert.Equal(t, 1, invites(p.a), "A is rung once, for the first call")

	p.hangupCaller(t)
	_, _ = first.wait(t)
}

// Scenario (queues): "The first announcement comes after the configured
// delay" (the E row). The queue announces the position 10 s after joining;
// an ARI events connection under its own Stasis application, subscribed to
// the caller's channel, sees PlaybackStarted of sound:queue-thereare on
// that channel, which is in the entry's holding bridge. It must not connect
// as the app's application: the engine would hand the application to the
// test and the app stops receiving call events (ApplicationReplaced).
func TestQueues_PositionAnnouncementPlaysOnCallerChannel(t *testing.T) {
	p := newQueueRig(t, "QUEUE_STRATEGY_LONGEST_IDLE", map[string]any{
		"announceMode": "QUEUE_ANNOUNCE_MODE_POSITION", "announceFirstSeconds": 10,
	})
	p.login(t, p.a, false)
	p.enterQueueFlow(t, 0)

	observer := fmt.Sprintf("e2e-observer-%d", time.Now().UnixNano())
	user, pass := ariCreds()
	conn, resp, err := websocket.DefaultDialer.Dial("ws://localhost:8088/ari/events?app="+observer+"&api_key="+user+":"+pass, nil)
	require.NoError(t, err, "observe the engine's ARI events under a separate application")
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	t.Cleanup(func() { _ = conn.Close() })
	type playback struct{ media, target string }
	started := make(chan playback, 16)
	go func() {
		for {
			var ev struct {
				Type     string `json:"type"`
				Playback struct {
					MediaURI  string `json:"media_uri"`
					TargetURI string `json:"target_uri"`
				} `json:"playback"`
			}
			if conn.ReadJSON(&ev) != nil {
				return
			}
			if ev.Type == "PlaybackStarted" {
				select {
				case started <- playback{ev.Playback.MediaURI, ev.Playback.TargetURI}:
				default:
				}
			}
		}
	}()

	caller := p.startCaller(nil, 40*time.Second)
	e := p.awaitEntry(t, nil, 15*time.Second, "the caller waits", func(e queueEntryRow) bool { return e.status == "waiting" })
	held, ok := holdingBridgeChannels(t, e.id)
	require.True(t, ok && len(held) > 0, "the caller is in the holding bridge")
	for _, ch := range held { // before the 10 s announcement is due
		require.Equal(t, http.StatusOK, ariPost(t, "/applications/"+observer+"/subscription?eventSource=channel:"+ch),
			"subscribe the observer to the caller's channel")
	}
	var got *playback
	deadline := time.After(35 * time.Second)
	for got == nil {
		select {
		case pb := <-started:
			if strings.Contains(pb.media, "queue-thereare") {
				got = &pb
			}
		case <-deadline:
			t.Fatal("no position announcement (sound:queue-thereare) was played on the engine")
		}
	}
	channelID := strings.TrimPrefix(got.target, "channel:")
	assert.NotEqual(t, got.target, channelID, "the playback targets a channel, not the bridge (SPIKE-Q2)")
	chans, ok := holdingBridgeChannels(t, e.id)
	require.True(t, ok, "the caller is still in the holding bridge")
	assert.Contains(t, chans, channelID, "the announcement plays on the waiting caller's channel")
	p.hangupCaller(t)
	_, _ = caller.wait(t)
}

// updateQueue replaces the queue's settings with the slice-3 defaults plus
// overrides (UpdateQueue takes the whole settings message and the etag).
func (p *queueRig) updateQueue(t *testing.T, overrides map[string]any) {
	t.Helper()
	var got struct {
		Queue struct {
			Etag string `json:"etag"`
		} `json:"queue"`
	}
	p.call(t, "PbxService/GetQueue", p.token, map[string]any{"tenantId": p.tenant.String(), "queueId": p.queueID}, &got, http.StatusOK)
	p.call(t, "PbxService/UpdateQueue", p.token, map[string]any{
		"tenantId": p.tenant.String(), "queueId": p.queueID, "etag": got.Queue.Etag,
		"settings": queueSettings("E2E queue "+uniqueNumber(), "QUEUE_STRATEGY_LONGEST_IDLE", overrides),
	}, nil, http.StatusOK)
}

// ariPost sends an ARI POST with no body and returns the status.
func ariPost(t *testing.T, path string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ariBase+path, nil)
	require.NoError(t, err)
	req.SetBasicAuth(ariCreds())
	resp, err := e2eHTTP.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}
