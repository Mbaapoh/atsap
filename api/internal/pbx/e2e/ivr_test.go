//go:build e2e

// pbx-ivr-flow-graph (D-91) slice 1, on the running app and live
// Asterisk: a carrier call to a flow's DID is stepped through the flow's
// graph by the telephony session and rings the destination the schedule
// branch names. These are the first IVR e2e tests.
//
// No host SIP port is used, so the owner's phones on UDP 5070/5071 are
// never touched: the carrier is a container on the engine network (the
// named-carrier pattern of host_resolution_test.go), and the extensions
// register with a Contact on a second port of that same container, where
// a tiny UAS answers every INVITE and logs its Request-URI.
package e2e_test

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
)

// flowUASPort is the port the container UAS listens on, beside the
// carrier's own 5060.
const flowUASPort = 5062

// flowUASScript answers SIP on flowUASPort: 180 then 200 with SDP for an
// INVITE (logging its Request-URI to /tmp/uas.log), 200 for BYE, CANCEL
// and OPTIONS, nothing for ACK.
const flowUASScript = `import socket, sys
ip, port = sys.argv[1], int(sys.argv[2])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind(("0.0.0.0", port))
log = open("/tmp/uas.log", "a", buffering=1)
sdp = "v=0\r\no=- 1 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio 18102 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n" % (ip, ip)
keep = ("via", "v", "from", "f", "to", "t", "call-id", "i", "cseq")
while True:
    data, addr = s.recvfrom(65535)
    msg = data.decode("latin1")
    head = msg.split("\r\n\r\n", 1)[0].split("\r\n")
    parts = head[0].split(" ")
    method = parts[0]
    if method == "ACK" or method.startswith("SIP/"):
        continue
    if method == "INVITE":
        log.write(parts[1] + "\n")
    hdrs = [h for h in head[1:] if h.split(":", 1)[0].strip().lower() in keep]
    def respond(code, reason, body=""):
        out = []
        for h in hdrs:
            name = h.split(":", 1)[0].strip().lower()
            if name in ("to", "t") and ";tag=" not in h:
                h += ";tag=uas" + str(port)
            out.append(h)
        out.append("Contact: <sip:uas@%s:%d>" % (ip, port))
        if body:
            out.append("Content-Type: application/sdp")
        out.append("Content-Length: %d" % len(body))
        s.sendto(("SIP/2.0 %d %s\r\n" % (code, reason) + "\r\n".join(out) + "\r\n\r\n" + body).encode(), addr)
    if method == "INVITE":
        respond(180, "Ringing")
        respond(200, "OK", sdp)
    else:
        respond(200, "OK")
`

// flowRig is a tenant whose trunk recognises a containerised carrier, with
// two extensions registered at the container's UAS: one for the open
// branch and one for the closed branch, so a test can tell which rang.
type flowRig struct {
	*rig
	carrier      namedCarrier
	open, closed extension
	number       string
}

func newFlowRig(t *testing.T) *flowRig {
	t.Helper()
	r := newRig(t)
	carrier := startNamedCarrier(t)
	out, err := exec.Command("docker", "exec", "-d", carrier.name, "python3", "-c", flowUASScript, // #nosec G204 -- fixed test command
		carrier.addr, fmt.Sprint(flowUASPort)).CombinedOutput()
	require.NoError(t, err, "start the container UAS: %s", out)

	p := &flowRig{rig: r, carrier: carrier,
		number: fmt.Sprintf("+4420755%05d", rand.Intn(100_000))} // fixture naming, not security
	r.call(t, "PbxService/CreateTrunk", r.token, map[string]any{
		"tenantId": r.tenant.String(), "name": "IVR carrier", "host": "sip.ivr-carrier.invalid", "port": 5060,
		"channelLimit": 4, "inboundAddresses": []string{carrier.addr},
	}, nil, http.StatusOK)

	uas := &agent{host: carrier.addr, port: flowUASPort}
	var secret string
	p.open, secret = r.createExtension(t, uniqueNumber())
	registerAgent(t, uas, p.open.AuthUsername, secret)
	p.closed, secret = r.createExtension(t, uniqueNumber())
	registerAgent(t, uas, p.closed.AuthUsername, secret)
	for _, e := range []extension{p.open, p.closed} {
		id := e.ExtensionID
		require.Eventually(t, func() bool { return r.registrationStatus(t, id) == "REGISTRATION_STATUS_REGISTERED" },
			5*time.Second, 200*time.Millisecond, "extension %s registers at the container UAS", e.Number)
	}

	// Registered after newRig's cleanups, so it runs before them (LIFO):
	// end any call still up and remove the flows before the extensions
	// and the trunk are released through the API.
	t.Cleanup(func() {
		ctx := context.Background()
		// HangupCall ends only calls placed through PlaceCall (D6), so an
		// inbound carrier call is ended at the engine: every channel
		// bridged with the carrier leg to this rig's DID. The container
		// UAS answers and never BYEs, so a call left up would keep its
		// licence channel reserved for the rest of the suite.
		p.hangupEngineCalls(t)
		if !assert.Eventually(t, func() bool { return p.liveCalls(t) == 0 }, 10*time.Second, 200*time.Millisecond) {
			t.Errorf("cleanup left %d calls up for tenant %s", p.liveCalls(t), r.tenant)
		}
		if err := r.pool.WithTenant(ctx, r.tenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, stmt := range []string{
				`DELETE FROM ivr_flows WHERE tenant_id = $1`,
				`DELETE FROM placed_call_legs WHERE tenant_id = $1`,
			} {
				if _, err := tx.Exec(ctx, stmt, r.tenant.String()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Errorf("cleanup left IVR rows behind for tenant %s: %v", r.tenant, err)
		}
	})
	return p
}

// liveCalls counts the calls in p's tenant that have not terminated.
func (p *flowRig) liveCalls(t *testing.T) int {
	t.Helper()
	var n int
	if err := p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM calls WHERE state <> 'Terminated'`).Scan(&n)
	}); err != nil {
		t.Errorf("count live calls: %v", err)
	}
	return n
}

// hangupEngineCalls hangs up the carrier legs dialled to p's DID and every
// channel bridged with them, read from the engine's concise channel list
// (fields: 0 channel, 2 extension, 12 bridge id).
func (p *flowRig) hangupEngineCalls(t *testing.T) {
	t.Helper()
	lines := strings.Split(engineCLI(t, "core show channels concise"), "\n")
	bridges := map[string]bool{}
	var hangup []string
	for _, line := range lines {
		f := strings.Split(strings.TrimSpace(line), "!")
		if len(f) > 12 && f[2] == p.number {
			hangup = append(hangup, f[0])
			if f[12] != "" {
				bridges[f[12]] = true
			}
		}
	}
	for _, line := range lines {
		f := strings.Split(strings.TrimSpace(line), "!")
		if len(f) > 12 && f[2] != p.number && bridges[f[12]] {
			hangup = append(hangup, f[0])
		}
	}
	for _, ch := range hangup {
		engineCLI(t, "channel request hangup "+ch)
	}
}

// invited reads the Request-URIs the container UAS has been sent.
func (p *flowRig) invited(t *testing.T) string {
	t.Helper()
	out, _ := exec.Command("docker", "exec", p.carrier.name, "cat", "/tmp/uas.log").CombinedOutput() // #nosec G204 -- fixed test command
	return string(out)
}

// insertV1Flow writes a flow and its revision exactly as the 0025 code
// did, the way flow_store_integration_test.go's insertV1Row does: the v1
// columns only, so schema_version takes its default (1) and graph stays
// NULL. Publishing through today's API would write a v2 graph and never
// exercise the conversion on read this test exists to prove.
func (p *flowRig) insertV1Flow(t *testing.T, startMinute, endMinute int) string {
	t.Helper()
	flowID := shareddomain.NewFlowID().String()
	var principal string
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM principals WHERE tenant_id = $1 LIMIT 1`, p.tenant.String()).Scan(&principal); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flows (id, tenant_id, number, name, active_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'Legacy v1', 1, now(), now())`,
			flowID, p.tenant.String(), strings.TrimPrefix(p.number, "+")); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions
			(tenant_id, flow_id, version, open_extension_id, closed_extension_id, business_start_minute, business_end_minute,
			 published_at, published_by)
			VALUES ($1, $2, 1, $3, $4, $5, $6, now(), $7)`,
			p.tenant.String(), flowID, p.open.ExtensionID, p.closed.ExtensionID, startMinute, endMinute, principal)
		return err
	}))
	return flowID
}

// storedForm reads a revision's schema_version and whether graph is NULL.
func (p *flowRig) storedForm(t *testing.T, flowID string) (schemaVersion int, graphNull bool) {
	t.Helper()
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT schema_version, graph IS NULL FROM ivr_flow_versions WHERE flow_id = $1 AND version = 1`,
			flowID).Scan(&schemaVersion, &graphNull)
	}))
	return schemaVersion, graphNull
}

// ringsOpenNotClosed dials the flow's DID from the carrier and asserts the
// open extension rang and the closed one did not.
func (p *flowRig) ringsOpenNotClosed(t *testing.T) {
	t.Helper()
	assert.Equal(t, "SIP/2.0 200 OK", p.carrier.dial(t, p.number), "the carrier's call to the flow DID is answered")
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.open.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the open extension rings (UAS saw: %q)", p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.closed.AuthUsername+"@", "the closed extension does not ring")
	assert.Equal(t, 1, p.callsTo(t, p.number), "one call is recorded to the flow DID")
}

// Scenario (pbx-core/call-flows): "A pre-graph revision still routes"
// (design D5). A revision stored before migration 0026, v1 columns only,
// is converted on read by the running app: a carrier call inside its UTC
// window rings the open extension, and the row is not rewritten.
func TestIVR_CarrierCallThroughConvertedV1Flow(t *testing.T) {
	p := newFlowRig(t)
	// A two-hour UTC window around now; the v1 window wraps midnight, so
	// the modulo is still a valid open window.
	now := time.Now().UTC()
	minute := now.Hour()*60 + now.Minute()
	start, end := (minute+1440-60)%1440, (minute+60)%1440
	flowID := p.insertV1Flow(t, start, end)
	sv, null := p.storedForm(t, flowID)
	require.Equal(t, 1, sv, "the fixture is a v1 row")
	require.True(t, null, "the fixture has no graph")

	p.ringsOpenNotClosed(t)

	sv, null = p.storedForm(t, flowID)
	assert.Equal(t, 1, sv, "routing a call does not rewrite schema_version")
	assert.True(t, null, "routing a call does not write a graph on the v1 row")
}

// Scenario (pbx-core/call-flows): "Open hours ring the open destination".
// A flow published through today's API (which stores a v2 graph) whose
// hours cover the whole day, so it is open whenever the suite runs: a
// carrier call to its DID rings the open extension. A stored schedule
// replaces the all-day window in slice 2.
func TestIVR_CarrierCallInsideHoursRingsOpenExtension(t *testing.T) {
	p := newFlowRig(t)
	var out struct {
		Flow struct {
			FlowID string `json:"flowId"`
		} `json:"flow"`
	}
	p.call(t, "PbxService/CreateFlow", p.token, map[string]any{
		"tenantId": p.tenant.String(), "number": p.number, "name": "All day",
		"config": map[string]any{
			"openExtensionId": p.open.ExtensionID, "closedExtensionId": p.closed.ExtensionID,
			"businessStartMinute": 0, "businessEndMinute": 0,
		},
	}, &out, http.StatusOK)
	sv, null := p.storedForm(t, out.Flow.FlowID)
	require.Equal(t, 2, sv, "a publish through the API stores a v2 revision")
	require.False(t, null, "with its graph")

	p.ringsOpenNotClosed(t)
}

// scheduleZoneAwayFromMidnight returns a zone whose local time is more
// than ten minutes from midnight, and today's weekday there, so the
// weekday cannot roll over between building the schedule and the call.
func scheduleZoneAwayFromMidnight(t *testing.T) (string, time.Weekday) {
	t.Helper()
	for _, name := range []string{"Africa/Douala", "Asia/Tokyo", "America/New_York"} {
		loc, err := time.LoadLocation(name)
		require.NoError(t, err)
		local := time.Now().In(loc)
		minute := local.Hour()*60 + local.Minute()
		if minute > 10 && minute < 1430 {
			return name, local.Weekday()
		}
	}
	t.Fatal("no candidate zone is away from midnight") // unreachable: the zones are hours apart
	return "", 0
}

// activateScheduleGraph stores a v2 revision 2 whose schedule node names
// scheduleID, open to p.open and closed to p.closed, and makes it active.
// Graph publishes through the API arrive with task 3.3; until then the
// test writes the row the store would, as schedules_integration_test.go's
// publishGraph does.
func (p *flowRig) activateScheduleGraph(t *testing.T, flowID, scheduleID string) {
	t.Helper()
	graph := fmt.Sprintf(`{"schema_version":2,"entry":"hours","nodes":{
		"hours":{"kind":"schedule","schedule":{"schedule_id":%q,"open":"open","closed":"closed"}},
		"open":{"kind":"goto","goto":{"destination":{"kind":"extension","ref":%q}}},
		"closed":{"kind":"goto","goto":{"destination":{"kind":"extension","ref":%q}}}}}`,
		scheduleID, p.open.ExtensionID, p.closed.ExtensionID)
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var principal string
		if err := tx.QueryRow(ctx, `SELECT id FROM principals WHERE tenant_id = $1 LIMIT 1`, p.tenant.String()).Scan(&principal); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions
			(tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_at, published_by)
			VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, now(), $4)`, p.tenant.String(), flowID, graph, principal); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 2 WHERE id = $1`, flowID)
		return err
	}))
}

// Scenario (pbx-core/call-flows): "Weekends are closed unless a range
// covers them", proven clock-independently: a stored schedule (created
// through CreateSchedule) opens all day on every local weekday except
// today's in its zone, so the call always lands on an uncovered weekday.
// A carrier call to the flow's DID rings the closed extension, not the
// open one.
func TestIVR_CallOnAnUncoveredWeekdayTakesClosedBranch(t *testing.T) {
	p := newFlowRig(t)
	zone, today := scheduleZoneAwayFromMidnight(t)
	var ranges []map[string]any
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if wd != today {
			ranges = append(ranges, map[string]any{"weekday": int(wd), "startMinute": 0, "endMinute": 1440})
		}
	}
	var sched struct {
		Schedule struct {
			ScheduleID string `json:"scheduleId"`
			TimeZone   string `json:"timeZone"`
		} `json:"schedule"`
	}
	p.call(t, "PbxService/CreateSchedule", p.token, map[string]any{
		"tenantId": p.tenant.String(), "name": "Every day but today", "timeZone": zone, "ranges": ranges,
	}, &sched, http.StatusOK)
	require.NotEmpty(t, sched.Schedule.ScheduleID)
	require.Equal(t, zone, sched.Schedule.TimeZone)
	t.Cleanup(func() {
		// Runs before newFlowRig's cleanup (LIFO) would delete the flow, so
		// drop the revision that names the schedule first.
		if err := p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, stmt := range []string{`DELETE FROM ivr_flows WHERE tenant_id = $1`, `DELETE FROM ivr_schedules WHERE tenant_id = $1`} {
				if _, err := tx.Exec(ctx, stmt, p.tenant.String()); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Errorf("cleanup left schedule rows behind for tenant %s: %v", p.tenant, err)
		}
	})

	var flow struct {
		Flow struct {
			FlowID string `json:"flowId"`
		} `json:"flow"`
	}
	p.call(t, "PbxService/CreateFlow", p.token, map[string]any{
		"tenantId": p.tenant.String(), "number": p.number, "name": "Stored schedule",
		"config": map[string]any{
			"openExtensionId": p.open.ExtensionID, "closedExtensionId": p.closed.ExtensionID,
			"businessStartMinute": 0, "businessEndMinute": 0,
		},
	}, &flow, http.StatusOK)
	p.activateScheduleGraph(t, flow.Flow.FlowID, sched.Schedule.ScheduleID)

	assert.Equal(t, "SIP/2.0 200 OK", p.carrier.dial(t, p.number), "the carrier's call to the flow DID is answered")
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.closed.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the closed extension rings on an uncovered weekday (UAS saw: %q)", p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.open.AuthUsername+"@", "the open extension does not ring")
	assert.Equal(t, 1, p.callsTo(t, p.number), "one call is recorded to the flow DID")
}
