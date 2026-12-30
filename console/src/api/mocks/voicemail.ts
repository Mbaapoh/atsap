// Test-only MSW handlers for the mailbox, phone PIN and voicemail settings
// contract (pbx-voicemail task 1.0c), typed by the generated PbxService
// descriptors in the same way as the agent and queue mocks (./agent,
// ./queue): requests are decoded with their generated schema and responses
// built with create(), so a contract change breaks these mocks at compile
// time. The console builds the Voicemail screens against them until task
// 1.4 lands the backend. They are stateless: each answer is derived from
// the request and the fixtures below, so no test leaks state into another.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { http, HttpResponse } from "msw";
import {
  MailboxSchema,
  PbxService,
  VoicemailFolder,
  VoicemailGreetingKind,
  VoicemailMessageSchema,
  VoicemailSettingsSchema,
  type Mailbox,
  type UpdateMailboxRequest,
  type VoicemailMessage,
  type VoicemailSettings,
} from "../gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "./agent";

const m = PbxService.method;

// The caller the mocks answer for: tenantA's principal in src/test/session,
// who owns extension 1001.
export const voicemailCallerPrincipalId = "p-a";

export const mailboxIds = {
  // 1001, the caller's own: a PIN set, the unavailable greeting and name.
  ana: "00000000-0000-4000-8000-000000000c01",
  // 1002, Ben's: a notify email, a locked PIN, a temporary greeting.
  ben: "00000000-0000-4000-8000-000000000c02",
  // 1003, unassigned and disabled, no PIN.
  lobby: "00000000-0000-4000-8000-000000000c03",
} as const;

export const mailboxExtensionIds = {
  ana: "00000000-0000-4000-8000-000000000e01",
  ben: "00000000-0000-4000-8000-000000000e02",
  lobby: "00000000-0000-4000-8000-000000000e03",
} as const;

type MailboxInit = Exclude<MessageInitShape<typeof MailboxSchema>, Mailbox>;

const mailbox = (init: MailboxInit): Mailbox =>
  create(MailboxSchema, { enabled: true, maxMessages: 100, maxMessageSeconds: 180, greetings: {}, ...init });

export const mailboxFixtures = {
  ana: mailbox({
    mailboxId: mailboxIds.ana,
    extensionId: mailboxExtensionIds.ana,
    extensionNumber: "1001",
    name: "Ana Ndip",
    newCount: 2,
    savedCount: 1,
    greetings: { unavailable: true, name: true },
    pinSet: true,
    ownerPrincipalId: voicemailCallerPrincipalId,
    ownerDisplayName: "Ana Ndip",
  }),
  ben: mailbox({
    mailboxId: mailboxIds.ben,
    extensionId: mailboxExtensionIds.ben,
    extensionNumber: "1002",
    name: "Ben Tabi",
    notifyEmail: "ben@example.com",
    maxMessages: 50,
    newCount: 0,
    savedCount: 4,
    greetings: { busy: true, temporary: true },
    pinSet: true,
    pinLocked: true,
    ownerPrincipalId: "00000000-0000-4000-8000-0000000000a2",
    ownerDisplayName: "Ben Tabi",
  }),
  lobby: mailbox({
    mailboxId: mailboxIds.lobby,
    extensionId: mailboxExtensionIds.lobby,
    extensionNumber: "1003",
    name: "Lobby",
    enabled: false,
  }),
};

const all: readonly Mailbox[] = [mailboxFixtures.ana, mailboxFixtures.ben, mailboxFixtures.lobby];
const byId = new Map(all.map((x) => [x.mailboxId, x]));
const byExtension = new Map(all.map((x) => [x.extensionId, x]));

// The documented defaults (GetVoicemailSettings comment; design D2).
export const defaultVoicemailSettings: VoicemailSettings = create(VoicemailSettingsSchema, {
  retentionDays: 180,
  emailLinkDays: 7,
  requirePinOwnDevice: true,
});

// The documented refusal texts (docs/API.md, pbx.proto; LLD-03 §3.4 item 7).
export const voicemailRefusalTexts = {
  mailboxNotFound: "Mailbox not found",
  messageNotFound: "Voicemail message not found",
  greetingNotFound: "Greeting not found",
  noSuchExtension: "No such extension",
  messageSeconds: "Between 10 and 600 seconds",
  messageCount: "Between 10 and 1000 messages",
  email: "Enter a valid email address",
  easyPin: "Use 4–10 digits that are not easy to guess",
  retention: "Keep messages between 7 and 3650 days",
  linkDays: "Links last between 1 and 30 days",
  listenReasonRequired: "Give a reason to listen to someone else's voicemail",
  corruptAudio: "This message's audio could not be read",
} as const;

export const voicemailMessageIds = {
  anaNew: "00000000-0000-4000-8000-000000000d01",
  anaSaved: "00000000-0000-4000-8000-000000000d02",
  anaExpiredLink: "00000000-0000-4000-8000-000000000d03",
  benNew: "00000000-0000-4000-8000-000000000d04",
} as const;

export const voicemailMediaTokens = {
  valid: "tok-valid-01",
  expired: "tok-expired-01",
  deleted: "tok-deleted-01",
  corrupt: "tok-corrupt-01",
} as const;

// Minimal valid 8 kHz 16-bit mono PCM WAV (44-byte RIFF/WAVE header + 160
// bytes = 10 ms of silence) served by the /media/rec/:token MSW fixture
// (pbx-voicemail task 4.0c).
function buildSilentWav(samples = 80): Uint8Array {
  const dataBytes = samples * 2;
  const buf = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(buf);
  const writeAscii = (offset: number, s: string) => {
    for (let i = 0; i < s.length; i++) view.setUint8(offset + i, s.charCodeAt(i));
  };
  writeAscii(0, "RIFF");
  view.setUint32(4, 36 + dataBytes, true);
  writeAscii(8, "WAVE");
  writeAscii(12, "fmt ");
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); // PCM
  view.setUint16(22, 1, true); // mono
  view.setUint32(24, 8000, true); // 8 kHz
  view.setUint32(28, 16000, true); // byte rate
  view.setUint16(32, 2, true); // block align
  view.setUint16(34, 16, true); // bits per sample
  writeAscii(36, "data");
  view.setUint32(40, dataBytes, true);
  return new Uint8Array(buf);
}

export const voicemailAudioFixture: Uint8Array = buildSilentWav(80);

type MessageInit = Exclude<MessageInitShape<typeof VoicemailMessageSchema>, VoicemailMessage>;

const ts = (iso: string) => timestampFromDate(new Date(iso));

const voicemailMessage = (init: MessageInit): VoicemailMessage => create(VoicemailMessageSchema, init);

export const voicemailMessageFixtures = {
  anaNew: voicemailMessage({
    messageId: voicemailMessageIds.anaNew,
    mailboxId: mailboxIds.ana,
    folder: VoicemailFolder.NEW,
    callerNumber: "+237670000011",
    callerName: "Marie Tchoumi",
    durationMs: 14_200,
    receivedAt: ts("2026-12-30T10:15:00Z"),
    expiresAt: ts("2027-06-28T10:15:00Z"),
    linkExpired: false,
  }),
  anaSaved: voicemailMessage({
    messageId: voicemailMessageIds.anaSaved,
    mailboxId: mailboxIds.ana,
    folder: VoicemailFolder.SAVED,
    callerNumber: "+237670000012",
    callerName: "Paul Fokou",
    durationMs: 28_500,
    receivedAt: ts("2026-12-28T09:00:00Z"),
    expiresAt: ts("2027-06-26T09:00:00Z"),
    linkExpired: false,
  }),
  anaExpiredLink: voicemailMessage({
    messageId: voicemailMessageIds.anaExpiredLink,
    mailboxId: mailboxIds.ana,
    folder: VoicemailFolder.SAVED,
    callerNumber: "+237670000013",
    callerName: "Claire Mballa",
    durationMs: 9_000,
    receivedAt: ts("2026-12-10T08:30:00Z"),
    expiresAt: ts("2027-06-08T08:30:00Z"),
    linkExpired: true,
  }),
  benNew: voicemailMessage({
    messageId: voicemailMessageIds.benNew,
    mailboxId: mailboxIds.ben,
    folder: VoicemailFolder.NEW,
    callerNumber: "+237670000020",
    callerName: "Denis Kamga",
    durationMs: 19_000,
    receivedAt: ts("2026-12-30T11:00:00Z"),
    expiresAt: ts("2027-06-28T11:00:00Z"),
    linkExpired: false,
  }),
};

const allMessages: readonly VoicemailMessage[] = [
  voicemailMessageFixtures.benNew,
  voicemailMessageFixtures.anaNew,
  voicemailMessageFixtures.anaSaved,
  voicemailMessageFixtures.anaExpiredLink,
];
const messageById = new Map(allMessages.map((x) => [x.messageId, x]));

const validMediaTokens = new Set<string>([
  voicemailMediaTokens.valid,
  ...Object.values(voicemailMessageIds).map((id) => `tok-${id}`),
]);

function parseSingleByteRange(header: string, total: number): [number, number] | "invalid" {
  const match = /^bytes=(\d*)-(\d*)$/.exec(header.trim());
  if (!match) return "invalid";
  const [, rawStart, rawEnd] = match;
  if (rawStart === "" && rawEnd === "") return "invalid";
  if (rawStart === "") {
    const suffix = Number(rawEnd);
    if (!Number.isInteger(suffix) || suffix <= 0) return "invalid";
    return [Math.max(0, total - suffix), total - 1];
  }
  const start = Number(rawStart);
  const end = rawEnd === "" ? total - 1 : Math.min(Number(rawEnd), total - 1);
  if (!Number.isInteger(start) || !Number.isInteger(end) || start < 0 || start >= total || end < start) {
    return "invalid";
  }
  return [start, end];
}

export const voicemailMediaHandler = http.get("http://localhost:3000/media/rec/:token", ({ params, request }) => {
  const token = typeof params.token === "string" ? params.token : "";
  if (token === voicemailMediaTokens.corrupt) {
    return new HttpResponse(voicemailRefusalTexts.corruptAudio, {
      status: 500,
      headers: { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "private, no-store" },
    });
  }
  if (!validMediaTokens.has(token)) {
    return new HttpResponse("Not Found", {
      status: 404,
      headers: { "Cache-Control": "private, no-store" },
    });
  }
  const total = voicemailAudioFixture.byteLength;
  const rangeHeader = request.headers.get("range");
  if (rangeHeader) {
    const parsed = parseSingleByteRange(rangeHeader, total);
    if (parsed === "invalid") {
      return new HttpResponse(null, {
        status: 416,
        headers: {
          "Content-Range": `bytes */${String(total)}`,
          "Cache-Control": "private, no-store",
        },
      });
    }
    const [start, end] = parsed;
    const slice = voicemailAudioFixture.slice(start, end + 1);
    return new HttpResponse(slice, {
      status: 206,
      headers: {
        "Content-Type": "audio/wav",
        "Accept-Ranges": "bytes",
        "Content-Range": `bytes ${String(start)}-${String(end)}/${String(total)}`,
        "Content-Length": String(slice.byteLength),
        "Cache-Control": "private, no-store",
      },
    });
  }
  return new HttpResponse(voicemailAudioFixture.slice(), {
    status: 200,
    headers: {
      "Content-Type": "audio/wav",
      "Accept-Ranges": "bytes",
      "Content-Length": String(total),
      "Cache-Control": "private, no-store",
    },
  });
});

const t = voicemailRefusalTexts;
const notFound = new ConnectRefusal("not_found", t.mailboxNotFound);
const notPermitted = new ConnectRefusal("permission_denied", "not permitted");

// isEasyPin applies the documented PIN rule: 4-10 digits, not one repeated
// digit, not an ascending or descending run, not the extension number.
export function isEasyPin(pin: string, extensionNumber: string): boolean {
  if (!/^\d{4,10}$/.test(pin) || pin === extensionNumber) return true;
  const digits = pin.split("").map(Number);
  const steps = digits.slice(1).map((d, i) => d - (digits[i] ?? d));
  return steps.every((s) => s === 0) || steps.every((s) => s === 1) || steps.every((s) => s === -1);
}

function refuseUpdate(req: UpdateMailboxRequest): ConnectRefusal | null {
  const s = req.maxMessageSeconds;
  if (s !== undefined && (s < 10 || s > 600)) return new ConnectRefusal("invalid_argument", t.messageSeconds);
  const n = req.maxMessages;
  if (n !== undefined && (n < 10 || n > 1000)) return new ConnectRefusal("invalid_argument", t.messageCount);
  const e = req.notifyEmail;
  if (e !== undefined && e !== "" && (e.length > 254 || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(e))) {
    return new ConnectRefusal("invalid_argument", t.email);
  }
  return null;
}

// VoicemailRole is who the mocks answer as: a tenant administrator who also
// owns 1001 (pbx.voicemail.read_any and write), or 1001's owner with
// pbx.self.voicemail alone.
export type VoicemailRole = "admin" | "owner";

// voicemailHandlersAs answers the six slice-1 RPCs as role would be
// answered. Tests needing another answer override one with
// server.use(pbxHandler(...)).
export function voicemailHandlersAs(role: VoicemailRole) {
  const admin = role === "admin";
  // What the caller may see: everything as an administrator, else only
  // their own mailbox (another one answers NOT_FOUND).
  const visible = (id: string): Mailbox | undefined => {
    const x = byId.get(id);
    return x && (admin || x.ownerPrincipalId === voicemailCallerPrincipalId) ? x : undefined;
  };
  return [
    pbxHandler(m.listMailboxes, (req) => {
      const list = all.filter((x) => (admin && !req.ownedOnly) || x.ownerPrincipalId === voicemailCallerPrincipalId);
      const limit = req.limit <= 0 ? 50 : Math.min(req.limit, 200);
      return { mailboxes: list.slice(req.offset, req.offset + limit) };
    }),
    pbxHandler(m.getMailbox, (req) => {
      const x = visible(req.mailboxId);
      return x ? { mailbox: x } : notFound;
    }),
    pbxHandler(m.updateMailbox, (req) => {
      const x = visible(req.mailboxId);
      if (!x) return notFound;
      const adminOnly = req.enabled !== undefined || req.maxMessages !== undefined || req.maxMessageSeconds !== undefined;
      if (adminOnly && !admin) return notPermitted;
      const refusal = refuseUpdate(req);
      if (refusal) return refusal;
      return {
        mailbox: {
          ...x,
          enabled: req.enabled ?? x.enabled,
          notifyEmail: req.notifyEmail ?? x.notifyEmail,
          maxMessages: req.maxMessages ?? x.maxMessages,
          maxMessageSeconds: req.maxMessageSeconds ?? x.maxMessageSeconds,
        },
      };
    }),
    pbxHandler(m.setPhonePin, (req) => {
      const x = byExtension.get(req.extensionId);
      if (!x) return new ConnectRefusal("not_found", t.noSuchExtension);
      if (!admin && x.ownerPrincipalId !== voicemailCallerPrincipalId) return notPermitted;
      if (isEasyPin(req.pin, x.extensionNumber)) return new ConnectRefusal("invalid_argument", t.easyPin);
      return { mailbox: { ...x, pinSet: true, pinLocked: false } };
    }),
    pbxHandler(m.getVoicemailSettings, () => (admin ? { settings: defaultVoicemailSettings } : notPermitted)),
    pbxHandler(m.updateVoicemailSettings, (req) => {
      if (!admin) return notPermitted;
      const s = req.settings;
      if (!s) return new ConnectRefusal("invalid_argument", "invalid input: settings");
      if (s.retentionDays < 7 || s.retentionDays > 3650) return new ConnectRefusal("invalid_argument", t.retention);
      if (s.emailLinkDays < 1 || s.emailLinkDays > 30) return new ConnectRefusal("invalid_argument", t.linkDays);
      return { settings: s };
    }),
    // Slice-4 RPCs (pbx-voicemail task 4.0c).
    pbxHandler(m.listVoicemails, (req) => {
      const mb = visible(req.mailboxId);
      if (!mb) return notFound;
      const filtered = allMessages.filter(
        (x) => x.mailboxId === mb.mailboxId && (req.folder === VoicemailFolder.UNSPECIFIED || x.folder === req.folder),
      );
      const limit = req.limit <= 0 ? 50 : Math.min(req.limit, 200);
      return { messages: filtered.slice(req.offset, req.offset + limit) };
    }),
    pbxHandler(m.getVoicemail, (req) => {
      const msg = messageById.get(req.messageId);
      if (!msg || !visible(msg.mailboxId)) return new ConnectRefusal("not_found", t.messageNotFound);
      return { message: msg };
    }),
    pbxHandler(m.getVoicemailPlaybackURL, (req) => {
      const msg = messageById.get(req.messageId);
      const mb = msg ? visible(msg.mailboxId) : undefined;
      if (!msg || !mb) return new ConnectRefusal("not_found", t.messageNotFound);
      const isOwner = mb.ownerPrincipalId === voicemailCallerPrincipalId;
      if (!isOwner && (req.reason === undefined || req.reason.trim() === "")) {
        return new ConnectRefusal("invalid_argument", t.listenReasonRequired);
      }
      return {
        url: `/media/rec/tok-${msg.messageId}`,
        expiresAt: timestampFromDate(new Date(Date.now() + 5 * 60 * 1000)),
      };
    }),
    pbxHandler(m.markVoicemail, (req) => {
      if (req.messageIds.length === 0 || req.folder === VoicemailFolder.UNSPECIFIED) {
        return new ConnectRefusal("invalid_argument", "message_ids and folder are required");
      }
      for (const id of req.messageIds) {
        const msg = messageById.get(id);
        if (!msg || !visible(msg.mailboxId)) return new ConnectRefusal("not_found", t.messageNotFound);
      }
      return {};
    }),
    pbxHandler(m.deleteVoicemail, (req) => {
      if (req.messageIds.length === 0) {
        return new ConnectRefusal("invalid_argument", "message_ids is required");
      }
      for (const id of req.messageIds) {
        const msg = messageById.get(id);
        if (!msg || !visible(msg.mailboxId)) return new ConnectRefusal("not_found", t.messageNotFound);
      }
      return {};
    }),
    pbxHandler(m.deleteMailboxGreeting, (req) => {
      if (req.kind === VoicemailGreetingKind.UNSPECIFIED) {
        return new ConnectRefusal("invalid_argument", "greeting kind is required");
      }
      const mb = visible(req.mailboxId);
      if (!mb) return notFound;
      const g = mb.greetings;
      const hasGreeting =
        (req.kind === VoicemailGreetingKind.UNAVAILABLE && Boolean(g?.unavailable)) ||
        (req.kind === VoicemailGreetingKind.BUSY && Boolean(g?.busy)) ||
        (req.kind === VoicemailGreetingKind.NAME && Boolean(g?.name)) ||
        (req.kind === VoicemailGreetingKind.TEMPORARY && Boolean(g?.temporary));
      if (!hasGreeting) return new ConnectRefusal("not_found", t.greetingNotFound);
      return {};
    }),
    voicemailMediaHandler,
  ];
}

// voicemailHandlers are the defaults: the caller is a tenant administrator
// who owns 1001, in a tenant with mailboxes 1001, 1002 and 1003.
export const voicemailHandlers = voicemailHandlersAs("admin");
