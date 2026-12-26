import type { Page, WebSocketRoute } from "@playwright/test";

// A mocked SIP-over-WebSocket registrar and far end for the browser
// phone's mocked-browser specs (softphone-call-presence). It answers
// REGISTER, answers an INVITE with a real SDP answer made by a second
// RTCPeerConnection in the same page (so SIP.js accepts it), acknowledges
// BYE and CANCEL, and records every request line it receives. Media never
// flows; the SIP dialogs and the console's states are what is tested.

export const SIP_URL = "ws://sip.e2e.test/ws";

export interface SipMock {
  // requests lists the received request methods in order ("REGISTER",
  // "INVITE", "ACK", "BYE", …).
  requests: string[];
}

interface Parsed {
  method: string;
  headers: [string, string][];
  body: string;
}

function parse(text: string): Parsed | null {
  const [head = "", body = ""] = text.split("\r\n\r\n");
  const lines = head.split("\r\n");
  const start = lines.shift() ?? "";
  if (start.startsWith("SIP/2.0") || !start.includes("SIP/2.0")) return null;
  const headers = lines.map((l): [string, string] => {
    const i = l.indexOf(":");
    return [l.slice(0, i).trim(), l.slice(i + 1).trim()];
  });
  return { method: start.split(" ")[0] ?? "", headers, body };
}

function all(p: Parsed, name: string): string[] {
  return p.headers.filter(([k]) => k.toLowerCase() === name.toLowerCase()).map(([, v]) => v);
}

function response(req: Parsed, status: string, extra: string[] = [], body = ""): string {
  const to = all(req, "To")[0] ?? "";
  const lines = [
    `SIP/2.0 ${status}`,
    ...all(req, "Via").map((v) => `Via: ${v}`),
    `From: ${all(req, "From")[0] ?? ""}`,
    `To: ${to.includes(";tag=") ? to : `${to};tag=e2e${Math.random().toString(36).slice(2, 8)}`}`,
    `Call-ID: ${all(req, "Call-ID")[0] ?? ""}`,
    `CSeq: ${all(req, "CSeq")[0] ?? ""}`,
    ...extra,
    `Content-Length: ${new TextEncoder().encode(body).length}`,
  ];
  return `${lines.join("\r\n")}\r\n\r\n${body}`;
}

// answerFor makes an SDP answer to the browser phone's offer in the page
// itself, and keeps that far-end connection alive for the test.
async function answerFor(page: Page, offer: string): Promise<string> {
  return page.evaluate(async (sdp) => {
    const pc = new RTCPeerConnection();
    await pc.setRemoteDescription({ type: "offer", sdp });
    await pc.setLocalDescription(await pc.createAnswer());
    (window as unknown as { e2eFarEnd?: RTCPeerConnection[] }).e2eFarEnd = [...((window as unknown as { e2eFarEnd?: RTCPeerConnection[] }).e2eFarEnd ?? []), pc];
    return pc.localDescription?.sdp ?? "";
  }, offer);
}

async function handle(page: Page, ws: WebSocketRoute, mock: SipMock, text: string): Promise<void> {
  const req = parse(text);
  if (!req) return;
  mock.requests.push(req.method);
  switch (req.method) {
    case "REGISTER": {
      const contact = all(req, "Contact")[0] ?? "";
      ws.send(response(req, "200 OK", [`Contact: ${contact};expires=600`, "Expires: 600"]));
      return;
    }
    case "INVITE": {
      ws.send(response(req, "100 Trying"));
      const answer = await answerFor(page, req.body);
      const user = /sip:([^@;>]+)@/.exec(req.headers.find(([k]) => k === "To")?.[1] ?? "")?.[1] ?? "far";
      ws.send(response(req, "200 OK", [`Contact: <sip:${user}@sip.e2e.test;transport=ws>`, "Content-Type: application/sdp"], answer));
      return;
    }
    case "ACK":
      return;
    default:
      ws.send(response(req, "200 OK"));
  }
}

// mockSip intercepts the browser phone's signalling WebSocket.
export async function mockSip(page: Page): Promise<SipMock> {
  const mock: SipMock = { requests: [] };
  await page.routeWebSocket(SIP_URL, (ws) => {
    ws.onMessage((message) => {
      void handle(page, ws, mock, typeof message === "string" ? message : message.toString("utf8"));
    });
  });
  return mock;
}
