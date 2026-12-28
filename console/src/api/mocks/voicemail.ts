// Test-only MSW handlers for the mailbox, phone PIN and voicemail settings
// contract (pbx-voicemail task 1.0c), typed by the generated PbxService
// descriptors in the same way as the agent and queue mocks (./agent,
// ./queue): requests are decoded with their generated schema and responses
// built with create(), so a contract change breaks these mocks at compile
// time. The console builds the Voicemail screens against them until task
// 1.4 lands the backend. They are stateless: each answer is derived from
// the request and the fixtures below, so no test leaks state into another.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  MailboxSchema,
  PbxService,
  VoicemailSettingsSchema,
  type Mailbox,
  type UpdateMailboxRequest,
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
  noSuchExtension: "No such extension",
  messageSeconds: "Between 10 and 600 seconds",
  messageCount: "Between 10 and 1000 messages",
  email: "Enter a valid email address",
  easyPin: "Use 4–10 digits that are not easy to guess",
  retention: "Keep messages between 7 and 3650 days",
  linkDays: "Links last between 1 and 30 days",
} as const;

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
  ];
}

// voicemailHandlers are the defaults: the caller is a tenant administrator
// who owns 1001, in a tenant with mailboxes 1001, 1002 and 1003.
export const voicemailHandlers = voicemailHandlersAs("admin");
