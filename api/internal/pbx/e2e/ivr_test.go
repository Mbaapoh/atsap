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
	"encoding/json"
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

// activateScheduleGraph publishes, through the API, a graph whose schedule
// node names scheduleID, open to p.open and closed to p.closed; the
// publish makes it the active revision.
func (p *flowRig) activateScheduleGraph(t *testing.T, flowID, scheduleID string) {
	t.Helper()
	gotoExtension := func(id string) map[string]any {
		return map[string]any{"goto": map[string]any{"destination": map[string]any{"kind": "extension", "ref": id}}}
	}
	p.call(t, "PbxService/PublishFlow", p.token, map[string]any{
		"tenantId": p.tenant.String(), "flowId": flowID,
		"graph": map[string]any{"entry": "hours", "nodes": map[string]any{
			"hours":  map[string]any{"schedule": map[string]any{"scheduleId": scheduleID, "open": "open", "closed": "closed"}},
			"open":   gotoExtension(p.open.ExtensionID),
			"closed": gotoExtension(p.closed.ExtensionID),
		}},
	}, nil, http.StatusOK)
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

// --- DTMF on the caller leg (task 3.5/4.3; gap G1) ---------------------

// callerScript is a carrier's call that keeps talking: it sends an INVITE
// offering PCMU and RFC 4733 telephone-event, ACKs the 200, streams
// silence on the RTP port it offered and sends the digits it is given as
// RFC 4733 events at the times it is given (seconds after the ACK), then
// holds the call for a while and exits without a BYE (the test's cleanup
// ends it in Asterisk). argv: number, JSON [[seconds, digit], ...], hold
// seconds. It prints the final status line of the INVITE, then
// "sent <digit>" per digit.
const callerScript = `import json, random, re, select, socket, struct, subprocess, sys, time
number, steps, hold = sys.argv[1], json.loads(sys.argv[2]), float(sys.argv[3])
ip = subprocess.check_output(["hostname", "-i"]).decode().split()[0]
rtp_port = 18100
sip = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
sip.bind(("0.0.0.0", 5060))
rtp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
rtp.bind(("0.0.0.0", rtp_port))
asterisk = (socket.gethostbyname("asterisk"), 5060)
r = str(random.getrandbits(40))
sdp = ("v=0\r\no=- 1 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\nm=audio %d RTP/AVP 0 101\r\n"
       "a=rtpmap:0 PCMU/8000\r\na=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-16\r\na=sendrecv\r\n") % (ip, ip, rtp_port)
call_id = "%s@%s" % (r, ip)
frm = "From: <sip:carrier@%s>;tag=%s" % (ip, r)
invite = ("INVITE sip:%s@asterisk:5060 SIP/2.0\r\nVia: SIP/2.0/UDP %s:5060;branch=z9hG4bK%s;rport\r\nMax-Forwards: 70\r\n%s\r\n"
          "To: <sip:%s@asterisk>\r\nCall-ID: %s\r\nCSeq: 1 INVITE\r\nContact: <sip:carrier@%s:5060>\r\n"
          "Content-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s") % (number, ip, r, frm, number, call_id, ip, len(sdp), sdp)
sip.sendto(invite.encode(), asterisk)
final = None
deadline = time.time() + 5
while final is None and time.time() < deadline:
    if not select.select([sip], [], [], 0.2)[0]:
        continue
    msg = sip.recvfrom(65535)[0].decode("latin1")
    m = re.match(r"SIP/2.0 (\d+) ", msg)
    if m and int(m.group(1)) >= 200:
        final = msg
if final is None:
    print("no final response")
    sys.exit(0)
print(final.split("\r\n")[0], flush=True)
if not final.startswith("SIP/2.0 2"):
    sys.exit(0)
to = [h for h in final.split("\r\n") if h.lower().startswith("to:")][0]
ack = ("ACK sip:%s@%s:5060 SIP/2.0\r\nVia: SIP/2.0/UDP %s:5060;branch=z9hG4bK%sa\r\nMax-Forwards: 70\r\n%s\r\n%s\r\n"
       "Call-ID: %s\r\nCSeq: 1 ACK\r\nContent-Length: 0\r\n\r\n") % (number, asterisk[0], ip, r, frm, to, call_id)
sip.sendto(ack.encode(), asterisk)
remote = None
mm = re.search(r"c=IN IP4 (\S+)", final.split("\r\n\r\n", 1)[1])
mp = re.search(r"m=audio (\d+) ", final.split("\r\n\r\n", 1)[1])
remote = (mm.group(1), int(mp.group(1)))
pt_event = 101
pe = re.search(r"a=rtpmap:(\d+) telephone-event", final)
if pe:
    pt_event = int(pe.group(1))
ssrc = random.getrandbits(32)
seq, ts = random.getrandbits(16), random.getrandbits(32)
def packet(pt, marker, payload):
    global seq
    seq = (seq + 1) & 0xFFFF
    return struct.pack("!BBHII", 0x80, (0x80 if marker else 0) | pt, seq, ts, ssrc) + payload
heard = []
def drain():
    # Audio the engine sends (payload type 0): contiguous packets are one
    # burst, a gap over 0.3 s starts the next (ivr-caller-feedback 1.3).
    while select.select([rtp], [], [], 0)[0]:
        data = rtp.recvfrom(65535)[0]
        if len(data) > 12 and data[1] & 0x7F == 0:
            at = time.time() - start
            if heard and at - heard[-1][1] < 0.3:
                heard[-1][1] = at
            else:
                heard.append([at, at])
codes = {"*": 10, "#": 11}
start = time.time()
pending = sorted(steps)
last = 0.0
while True:
    now = time.time() - start
    if pending and now >= pending[0][0]:
        at, digit = pending.pop(0)
        ev = codes.get(digit) if digit in codes else int(digit)
        ev_ts = ts
        for k in range(1, 8):
            first = k == 1
            end = k > 5
            dur = 160 * min(k, 6)
            ts_save, ts = ts, ev_ts
            rtp.sendto(packet(pt_event, first, struct.pack("!BBH", ev, (0x80 if end else 0) | 10, dur)), remote)
            ts = ts_save
            time.sleep(0.02)
        ts = ev_ts + 160 * 8
        print("sent " + digit, flush=True)
        last = time.time() - start
        continue
    if not pending and time.time() - start > last + hold:
        break
    rtp.sendto(packet(0, False, b"\xff" * 160), remote)
    ts += 160
    drain()
    time.sleep(0.02)
for a, b in heard:
    print("audio %.2f %.2f" % (a, b), flush=True)
`

// callWithDigits dials number from the carrier container as a caller who
// sends each step's digit that many seconds after the call is answered,
// and returns the INVITE's final status line and the digits it sent.
func (p *flowRig) callWithDigits(t *testing.T, number string, steps [][2]any, hold time.Duration) (status string, sent []string) {
	t.Helper()
	status, sent, _ = p.callWithAudio(t, number, steps, hold)
	return status, sent
}

// audioBurst is a stretch of audio the caller heard from the engine,
// in seconds after the call was answered.
type audioBurst struct{ start, end float64 }

func (b audioBurst) length() float64 { return b.end - b.start }

// callWithAudio is callWithDigits that also returns the bursts of audio
// the caller received, in order: the prompt, an announcement and the
// prompt again arrive as bursts the test measures.
func (p *flowRig) callWithAudio(t *testing.T, number string, steps [][2]any, hold time.Duration) (status string, sent []string, heard []audioBurst) {
	t.Helper()
	enc, err := json.Marshal(steps)
	require.NoError(t, err)
	out, err := exec.Command("docker", "exec", p.carrier.name, "python3", "-c", callerScript, // #nosec G204 -- fixed test command
		number, string(enc), fmt.Sprint(hold.Seconds())).CombinedOutput()
	require.NoError(t, err, "the caller script: %s", out)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		switch {
		case strings.HasPrefix(line, "sent "):
			sent = append(sent, strings.TrimPrefix(line, "sent "))
		case strings.HasPrefix(line, "audio "):
			var b audioBurst
			_, err := fmt.Sscanf(line, "audio %f %f", &b.start, &b.end)
			require.NoError(t, err, "audio line %q", line)
			heard = append(heard, b)
		case status == "":
			status = line
		}
	}
	return status, sent, heard
}

// publishMenuGraph creates a flow on p's DID and publishes graph as its
// active revision through PublishFlow.
func (p *flowRig) publishMenuGraph(t *testing.T, name string, graph map[string]any) {
	t.Helper()
	var flow struct {
		Flow struct {
			FlowID string `json:"flowId"`
		} `json:"flow"`
	}
	p.call(t, "PbxService/CreateFlow", p.token, map[string]any{
		"tenantId": p.tenant.String(), "number": p.number, "name": name,
		"config": map[string]any{
			"openExtensionId": p.open.ExtensionID, "closedExtensionId": p.closed.ExtensionID,
			"businessStartMinute": 0, "businessEndMinute": 0,
		},
	}, &flow, http.StatusOK)
	p.call(t, "PbxService/PublishFlow", p.token, map[string]any{
		"tenantId": p.tenant.String(), "flowId": flow.Flow.FlowID, "graph": graph,
	}, nil, http.StatusOK)
}

func gotoExt(id string) map[string]any {
	return map[string]any{"goto": map[string]any{"destination": map[string]any{"kind": "extension", "ref": id}}}
}

// Scenario (pbx-core/call-flows): "A caller reaches a destination through
// two menus" (slice-3 gate, G1). A carrier call to the flow's DID hears the
// main menu, sends 1 as an RFC 4733 event on the caller leg, hears the
// sub-menu, sends 2, and the extension behind main/1/sub/2 rings; the
// extension behind sub/1 does not.
func TestIVR_CarrierCallThroughTwoLevelFlow(t *testing.T) {
	p := newFlowRig(t)
	p.publishMenuGraph(t, "Two levels", map[string]any{"entry": "main", "nodes": map[string]any{
		"main": map[string]any{"menu": map[string]any{"prompt": "sound:hello-world", "timeoutSeconds": 15, "retries": 0,
			"options": map[string]any{"1": "sub"}}},
		"sub": map[string]any{"menu": map[string]any{"prompt": "sound:hello-world", "timeoutSeconds": 15, "retries": 0,
			"options": map[string]any{"1": "wrong", "2": "right"}}},
		"right": gotoExt(p.open.ExtensionID),
		"wrong": gotoExt(p.closed.ExtensionID),
	}})

	status, sent := p.callWithDigits(t, p.number, [][2]any{{1.5, "1"}, {5.0, "2"}}, 4*time.Second)
	assert.Equal(t, "SIP/2.0 200 OK", status, "the carrier's call to the flow DID is answered")
	assert.Equal(t, []string{"1", "2"}, sent, "both digits went out on the caller leg")
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.open.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the extension behind 1 then 2 rings (UAS saw: %q)", p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.closed.AuthUsername+"@", "the sub-menu's other option does not ring")
	assert.Equal(t, 1, p.callsTo(t, p.number), "one call is recorded to the flow DID")
}

// Scenario (pbx-core/call-flows): "Direct dial reaches an extension"
// (slice-4 gate). A menu that allows direct dial takes the extension
// number the caller sends, ended by #, and rings that extension, while an
// option on * is not collected into the number.
func TestIVR_CarrierCallDirectDialsAnExtension(t *testing.T) {
	p := newFlowRig(t)
	p.publishMenuGraph(t, "Direct dial", map[string]any{"entry": "main", "nodes": map[string]any{
		"main": map[string]any{"menu": map[string]any{"prompt": "sound:hello-world", "timeoutSeconds": 15, "retries": 0,
			"directDial": true, "options": map[string]any{"*": "star"}}},
		"star": gotoExt(p.closed.ExtensionID),
	}})

	steps := [][2]any{}
	at := 1.5
	for _, d := range p.open.Number + "#" {
		steps = append(steps, [2]any{at, string(d)})
		at += 0.4
	}
	status, sent := p.callWithDigits(t, p.number, steps, 4*time.Second)
	assert.Equal(t, "SIP/2.0 200 OK", status, "the carrier's call to the flow DID is answered")
	assert.Equal(t, len(p.open.Number)+1, len(sent), "the number and the hash went out on the caller leg")
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.open.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the dialled extension %s rings (UAS saw: %q)", p.open.Number, p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.closed.AuthUsername+"@", "the star option does not ring")
}

// soundSeconds is the playing time of a stock GSM sound in the engine
// container: 33 bytes per 20 ms frame.
func soundSeconds(t *testing.T, name string) float64 {
	t.Helper()
	container := "deploy-asterisk-1"
	out, err := exec.Command("docker", "exec", container, "stat", "-c", "%s", // #nosec G204 -- fixed test command
		"/var/lib/asterisk/sounds/en/"+name+".gsm").CombinedOutput()
	require.NoError(t, err, "stat the sound %s: %s", name, out)
	var size int
	_, err = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &size)
	require.NoError(t, err)
	return float64(size) / 33 * 0.02
}

// feedbackMenu publishes a one-menu flow: a prompt, key 1 to the closed
// extension, and the two fallbacks on distinct extensions so a test can
// tell which rang: the invalid branch rings invalidExt, the no-input
// branch rings noInputExt.
func (p *flowRig) feedbackMenu(t *testing.T, timeoutSeconds int, invalidExt, noInputExt string) {
	t.Helper()
	p.publishMenuGraph(t, "Caller feedback", map[string]any{"entry": "main", "nodes": map[string]any{
		"main": map[string]any{"menu": map[string]any{"prompt": "sound:hello-world", "timeoutSeconds": timeoutSeconds, "retries": 1,
			"options": map[string]any{"1": "pick"}, "invalid": "wrong", "noInput": "silent"}},
		"pick":   gotoExt(p.closed.ExtensionID),
		"wrong":  gotoExt(invalidExt),
		"silent": gotoExt(noInputExt),
	}})
}

// Scenario (pbx-core/call-flows): "A wrong key is announced before the
// re-prompt" (ivr-caller-feedback 1.3; gap G1). A caller presses 9, a key
// with no option, after the prompt: the audio the caller hears next is the
// announcement and the prompt in one stretch (about 3.2 s + 1.4 s, against
// 1.4 s for the prompt alone). A second wrong key exhausts the one retry
// and the invalid branch rings, not the no-input branch.
func TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback(t *testing.T) {
	p := newFlowRig(t)
	// The default 5 s wait: the no-input timer starts when the 4.6 s
	// announcement and prompt finish (ivr-caller-feedback 1.5), so the
	// second key, 6 s after the first, still answers the re-prompt.
	p.feedbackMenu(t, 5, p.open.ExtensionID, p.closed.ExtensionID)
	prompt, announcement := soundSeconds(t, "hello-world"), soundSeconds(t, "pm-invalid-option")

	status, sent, heard := p.callWithAudio(t, p.number, [][2]any{{2.5, "9"}, {8.5, "9"}}, 4*time.Second)
	assert.Equal(t, "SIP/2.0 200 OK", status, "the carrier's call to the flow DID is answered")
	assert.Equal(t, []string{"9", "9"}, sent, "both wrong keys went out on the caller leg")
	require.GreaterOrEqual(t, len(heard), 2, "the caller hears the prompt, then the re-prompt (heard %v)", heard)
	assert.InDelta(t, prompt, heard[0].length(), 0.5, "the first stretch is the prompt alone (heard %v)", heard)
	assert.InDelta(t, announcement+prompt, heard[1].length(), 0.6,
		"after a wrong key the caller hears the announcement then the prompt in one stretch (heard %v)", heard)
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.open.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the invalid branch rings after the retries (open %s, closed %s; UAS saw: %q)", p.open.AuthUsername, p.closed.AuthUsername, p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.closed.AuthUsername+"@", "the no-input branch does not ring")
}

// Scenario (pbx-core/call-flows): "A timeout re-prompts without the
// announcement" (ivr-caller-feedback 1.3). A caller who presses nothing
// hears the prompt, then the prompt again with no announcement (the second
// stretch is as long as the first), then the no-input branch rings, not
// the invalid branch.
func TestIVR_CarrierNoDigitRepromptsThenFallback(t *testing.T) {
	p := newFlowRig(t)
	p.feedbackMenu(t, 3, p.closed.ExtensionID, p.open.ExtensionID)
	prompt := soundSeconds(t, "hello-world")

	status, sent, heard := p.callWithAudio(t, p.number, [][2]any{}, 11*time.Second)
	assert.Equal(t, "SIP/2.0 200 OK", status, "the carrier's call to the flow DID is answered")
	assert.Empty(t, sent, "the caller sent no key")
	require.Len(t, heard, 2, "the caller hears the prompt twice and nothing else (heard %v)", heard)
	assert.InDelta(t, prompt, heard[0].length(), 0.5, "the first stretch is the prompt (heard %v)", heard)
	assert.InDelta(t, prompt, heard[1].length(), 0.5, "a timeout re-prompt has no announcement (heard %v)", heard)
	require.Eventually(t, func() bool { return strings.Contains(p.invited(t), "sip:"+p.open.AuthUsername+"@") },
		10*time.Second, 200*time.Millisecond, "the no-input branch rings after the retries (UAS saw: %q)", p.invited(t))
	assert.NotContains(t, p.invited(t), "sip:"+p.closed.AuthUsername+"@", "the invalid branch does not ring")
}
