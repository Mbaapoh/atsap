//go:build e2e

// pbx-queues slice 1 (design D1, D9; LLD-03 §3.1.1), on the running app and
// live Asterisk: an agent logs in at an extension that a phone has
// registered, changes state through the public API, and goes
// NotReady(offline) when the phone stays unregistered past the grace.
//
// The phone is a Go UAS on a spare host port (5092), never the owner's
// baresip phones on 5070/5071: the extension is created by the test.
package e2e_test

import (
	"context"
	"net/http"
	"testing"
	"time"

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
