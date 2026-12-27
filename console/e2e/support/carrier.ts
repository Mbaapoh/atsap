import { execFileSync } from "node:child_process";

// A carrier on the dev rig for console rig specs that need a real inbound
// call (pbx-queues task 5.3: a caller waiting in a queue). It is the Go e2e
// suite's approach (api/internal/pbx/e2e: startNamedCarrier, callerScript):
// a throwaway container on the engine's Docker network sends raw SIP from
// its own address, which a trunk's inbound address list recognises, and
// keeps the call up with RTP until it is stopped. It binds nothing on the
// host, so the owner's phones (UDP 5070/5071) are never touched.

const NETWORK = process.env.ENGINE_NETWORK ?? "deploy_voip";
const IMAGE = process.env.CARRIER_IMAGE ?? "atsap-sipua:dev"; // any image with python3; already on the rig
const ENGINE = process.env.ENGINE_CONTAINER ?? "deploy-asterisk-1";

// callerScript dials argv[1], answers the engine's 200 with an ACK, sends
// silence (PCMU) for argv[2] seconds, then hangs up with a BYE. A BYE from
// the engine ends it early. Its first output line is the INVITE's final
// status line; it logs to /tmp/caller.log.
const callerScript = `import random, re, select, socket, struct, subprocess, sys, time
number, hold = sys.argv[1], float(sys.argv[2])
log = open("/tmp/caller.log", "a", buffering=1)
ip = subprocess.check_output(["hostname", "-i"]).decode().split()[0]
sip = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); sip.bind(("0.0.0.0", 5060))
rtp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); rtp.bind(("0.0.0.0", 18100))
engine = (socket.gethostbyname("asterisk"), 5060)
r = str(random.getrandbits(40))
sdp = ("v=0\\r\\no=- 1 1 IN IP4 %s\\r\\ns=-\\r\\nc=IN IP4 %s\\r\\nt=0 0\\r\\nm=audio 18100 RTP/AVP 0\\r\\na=rtpmap:0 PCMU/8000\\r\\na=sendrecv\\r\\n") % (ip, ip)
call_id = "%s@%s" % (r, ip)
frm = "From: <sip:carrier@%s>;tag=%s" % (ip, r)
invite = ("INVITE sip:%s@asterisk:5060 SIP/2.0\\r\\nVia: SIP/2.0/UDP %s:5060;branch=z9hG4bK%s;rport\\r\\nMax-Forwards: 70\\r\\n%s\\r\\n"
          "To: <sip:%s@asterisk>\\r\\nCall-ID: %s\\r\\nCSeq: 1 INVITE\\r\\nContact: <sip:carrier@%s:5060>\\r\\n"
          "Content-Type: application/sdp\\r\\nContent-Length: %d\\r\\n\\r\\n%s") % (number, ip, r, frm, number, call_id, ip, len(sdp), sdp)
sip.sendto(invite.encode(), engine)
final, deadline = None, time.time() + 10
while final is None and time.time() < deadline:
    if not select.select([sip], [], [], 0.2)[0]:
        continue
    msg = sip.recvfrom(65535)[0].decode("latin1")
    m = re.match(r"SIP/2.0 (\\d+) ", msg)
    if m and int(m.group(1)) >= 200:
        final = msg
if final is None:
    log.write("no final response\\n"); sys.exit(0)
log.write(final.split("\\r\\n")[0] + "\\n")
if not final.startswith("SIP/2.0 2"):
    sys.exit(0)
to = [h for h in final.split("\\r\\n") if h.lower().startswith("to:")][0]
def request(method, cseq, branch):
    return ("%s sip:%s@%s:5060 SIP/2.0\\r\\nVia: SIP/2.0/UDP %s:5060;branch=z9hG4bK%s;rport\\r\\nMax-Forwards: 70\\r\\n%s\\r\\n%s\\r\\n"
            "Call-ID: %s\\r\\nCSeq: %d %s\\r\\nContent-Length: 0\\r\\n\\r\\n") % (method, number, engine[0], ip, branch, frm, to, call_id, cseq, method)
sip.sendto(request("ACK", 1, r + "a").encode(), engine)
body = final.split("\\r\\n\\r\\n", 1)[1]
remote = (re.search(r"c=IN IP4 (\\S+)", body).group(1), int(re.search(r"m=audio (\\d+) ", body).group(1)))
ssrc, seq, ts = random.getrandbits(32), random.getrandbits(16), random.getrandbits(32)
start = time.time()
while time.time() - start < hold:
    seq, ts = (seq + 1) & 0xFFFF, (ts + 160) & 0xFFFFFFFF
    rtp.sendto(struct.pack("!BBHII", 0x80, 0, seq, ts, ssrc) + b"\\xff" * 160, remote)
    while select.select([rtp], [], [], 0)[0]:
        rtp.recvfrom(65535)
    if select.select([sip], [], [], 0)[0]:
        msg = sip.recvfrom(65535)[0].decode("latin1")
        if msg.startswith("BYE "):
            hdr = [h for h in msg.split("\\r\\n") if h.split(":")[0].lower() in ("via", "from", "to", "call-id", "cseq")]
            sip.sendto(("SIP/2.0 200 OK\\r\\n" + "\\r\\n".join(hdr) + "\\r\\nContent-Length: 0\\r\\n\\r\\n").encode(), engine)
            log.write("engine hung up\\n"); sys.exit(0)
    time.sleep(0.02)
sip.sendto(request("BYE", 2, r + "b").encode(), engine)
log.write("caller hung up\\n")
`;

export interface RigCarrier {
  // addr is the container's address on the engine network: the trunk's
  // inbound address.
  addr: string;
  // call dials number and holds the call for holdSeconds in the background.
  call: (number: string, holdSeconds: number) => void;
  // log is what the caller has written so far (final status, how it ended).
  log: () => string;
  // stop hangs up every engine channel dialled to number (and the channels
  // bridged with them) and removes the container.
  stop: (number: string) => void;
}

function docker(args: string[]): string {
  return execFileSync("docker", args, { encoding: "utf8" });
}

// engineHangup hangs up the channels dialled to number and every channel
// bridged with them, from the engine's concise channel list (fields:
// 0 channel, 2 extension, 12 bridge id), as the Go suite's
// hangupEngineCalls does.
function engineHangup(number: string): void {
  const rows = docker([
    "exec",
    ENGINE,
    "asterisk",
    "-rx",
    "core show channels concise",
  ])
    .split("\n")
    .map((l) => l.trim().split("!"))
    .filter((f) => f.length > 12);
  const bridges = new Set(
    rows.filter((f) => f[2] === number && f[12] !== "").map((f) => f[12]),
  );
  const hangup = rows
    .filter((f) => f[2] === number || (f[12] !== "" && bridges.has(f[12])))
    .map((f) => f[0]!);
  for (const ch of hangup)
    docker(["exec", ENGINE, "asterisk", "-rx", `channel request hangup ${ch}`]);
}

export function startCarrier(): RigCarrier {
  const name = `carrier-console-e2e-${String(Date.now() % 1_000_000_000)}`;
  docker([
    "run",
    "-d",
    "--rm",
    "--name",
    name,
    "--network",
    NETWORK,
    "--network-alias",
    name,
    "--entrypoint",
    "sleep",
    IMAGE,
    "300",
  ]);
  const addr = docker([
    "inspect",
    name,
    "--format",
    "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",
  ]).trim();
  return {
    addr,
    call: (number, holdSeconds) => {
      docker([
        "exec",
        "-d",
        name,
        "python3",
        "-c",
        callerScript,
        number,
        String(holdSeconds),
      ]);
    },
    log: () => {
      try {
        return docker(["exec", name, "cat", "/tmp/caller.log"]);
      } catch {
        return "";
      }
    },
    stop: (number) => {
      try {
        engineHangup(number);
      } finally {
        try {
          docker(["rm", "-f", name]);
        } catch {
          // already gone (--rm after sleep ended)
        }
      }
    },
  };
}
