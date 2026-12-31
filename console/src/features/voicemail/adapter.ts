import { create } from "@bufbuild/protobuf";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, toApiError, type ApiError, type ApiErrorKind } from "../../api/errors";
import {
  VoicemailFolder,
  VoicemailGreetingKind,
  VoicemailSettingsSchema,
  type Mailbox as WireMailbox,
  type VoicemailMessage as WireVoicemailMessage,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { useSession } from "../auth/adapter";
import { usePermissions } from "../auth/permissions";

// The voicemail feature adapter (pbx-voicemail tasks 1.5 & 4.5, frozen 1.0c
// and 4.0c contracts): mailboxes, messages, playback URLs, greetings and the
// tenant's voicemail settings as view models, and every refusal as console
// copy. The server's text is compared against the fixed texts the contract
// documents and shown from this file, never rendered as sent. No PIN,
// storage key or engine identifier ever crosses into the UI.

export type PinState = "set" | "unset" | "locked";

export type VoicemailFolderView = "new" | "saved";

export type GreetingKind = "unavailable" | "busy" | "name" | "temporary";

export interface Greetings {
  unavailable: boolean;
  busy: boolean;
  name: boolean;
  temporary: boolean;
}

export interface MailboxView {
  id: string;
  // extensionId is what a PIN is set on.
  extensionId: string;
  number: string;
  name: string;
  enabled: boolean;
  // notifyEmail: "" means the owner's sign-in email.
  notifyEmail: string;
  maxMessages: number;
  maxMessageSeconds: number;
  newCount: number;
  savedCount: number;
  greetings: Greetings;
  pin: PinState;
  // ownerId and ownerName are "" when the extension is unassigned.
  ownerId: string;
  ownerName: string;
}

export interface VoicemailMessageView {
  id: string;
  mailboxId: string;
  folder: VoicemailFolderView;
  callerNumber: string;
  callerName: string;
  durationMs: number;
  receivedAt: Date | null;
  expiresAt: Date | null;
  linkExpired: boolean;
}

export interface PlaybackGrant {
  url: string;
  expiresAt: Date | null;
}

export interface VoicemailSettings {
  retentionDays: number;
  emailLinkDays: number;
  requirePinOwnDevice: boolean;
}

// MailboxPatch is a partial update: an absent field is unchanged. An owner
// sends notifyEmail alone (the limits are the administrator's, design D9).
export interface MailboxPatch {
  enabled?: boolean;
  notifyEmail?: string;
  maxMessages?: number;
  maxMessageSeconds?: number;
}

export const CORRUPT_AUDIO_TEXT = "This message's audio could not be read";
export const EXPIRED_LINK_TEXT = "This link has expired; open Voicemail";
export const LISTEN_REASON_REQUIRED_TEXT = "Give a reason to listen to someone else's voicemail";
export const MAX_PLAYBACK_REMINTS = 2;
export const PLAYBACK_EXPIRY_SKEW_MS = 15_000;

// shouldRemintPlayback decides whether a media error on <audio> should mint
// a fresh short-lived URL or surface CORRUPT_AUDIO_TEXT:
// - Bounded at MAX_PLAYBACK_REMINTS per Play press (never reset by canPlay/loadedData).
// - Before any data loads (!loaded): allow 1 unconditional re-mint (covers clock skew / pre-load expiry).
// - After data loads (loaded): re-mint ONLY when at or past grant.expiresAt (minus skew margin),
//   so a mid-stream ErrCorrupt on a non-expired grant immediately shows CORRUPT_AUDIO_TEXT.
export function shouldRemintPlayback(
  grant: PlaybackGrant,
  loaded: boolean,
  remintCount: number,
  nowMs: number = Date.now(),
): boolean {
  if (remintCount >= MAX_PLAYBACK_REMINTS) return false;
  if (!loaded) return remintCount === 0;
  return grant.expiresAt !== null && nowMs >= grant.expiresAt.getTime() - PLAYBACK_EXPIRY_SKEW_MS;
}

// voicemailRef builds a voicemail destination's JSON ref (pbx-voicemail design D3).
export function voicemailRef(mailboxId: string): string {
  return JSON.stringify({ mailbox_id: mailboxId });
}

// parseVoicemailRef reads a voicemail destination's JSON ref; an unreadable
// or empty ref returns "".
export function parseVoicemailRef(ref: string): string {
  try {
    const v: unknown = JSON.parse(ref);
    if (typeof v === "object" && v !== null && "mailbox_id" in v && typeof v.mailbox_id === "string") {
      return v.mailbox_id;
    }
  } catch {
    // Not JSON: treated as unset below.
  }
  return "";
}

// mailboxLabel formats a mailbox for destination pickers: "1001 · Ana Ndip"
// or just its number when unnamed.
export function mailboxLabel(m: Pick<MailboxView, "number" | "name">): string {
  return m.name ? `${m.number} · ${m.name}` : m.number;
}

// formatDuration formats a voicemail duration in milliseconds as m:ss.
export function formatDuration(ms: number): string {
  const totalSec = Math.max(0, Math.round(ms / 1000));
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${String(mins)}:${String(secs).padStart(2, "0")}`;
}

// formatCaller displays caller name and number when both are present.
export function formatCaller(m: Pick<VoicemailMessageView, "callerName" | "callerNumber">): string {
  if (m.callerName && m.callerNumber) return `${m.callerName} (${m.callerNumber})`;
  return m.callerName || m.callerNumber || "Unknown caller";
}

function dateOrNull(ts: Timestamp | undefined): Date | null {
  return ts ? timestampDate(ts) : null;
}

function toView(x: WireMailbox): MailboxView {
  const g = x.greetings;
  return {
    id: x.mailboxId,
    extensionId: x.extensionId,
    number: x.extensionNumber,
    name: x.name,
    enabled: x.enabled,
    notifyEmail: x.notifyEmail,
    maxMessages: x.maxMessages,
    maxMessageSeconds: x.maxMessageSeconds,
    newCount: x.newCount,
    savedCount: x.savedCount,
    greetings: { unavailable: g?.unavailable ?? false, busy: g?.busy ?? false, name: g?.name ?? false, temporary: g?.temporary ?? false },
    pin: x.pinLocked ? "locked" : x.pinSet ? "set" : "unset",
    ownerId: x.ownerPrincipalId,
    ownerName: x.ownerDisplayName,
  };
}

function toMessageView(x: WireVoicemailMessage): VoicemailMessageView {
  return {
    id: x.messageId,
    mailboxId: x.mailboxId,
    folder: x.folder === VoicemailFolder.SAVED ? "saved" : "new",
    callerNumber: x.callerNumber,
    callerName: x.callerName,
    durationMs: x.durationMs,
    receivedAt: dateOrNull(x.receivedAt),
    expiresAt: dateOrNull(x.expiresAt),
    linkExpired: x.linkExpired,
  };
}

function toWireFolder(f: VoicemailFolderView): VoicemailFolder {
  return f === "saved" ? VoicemailFolder.SAVED : VoicemailFolder.NEW;
}

const wireGreetingKinds: Record<GreetingKind, VoicemailGreetingKind> = {
  unavailable: VoicemailGreetingKind.UNAVAILABLE,
  busy: VoicemailGreetingKind.BUSY,
  name: VoicemailGreetingKind.NAME,
  temporary: VoicemailGreetingKind.TEMPORARY,
};

// ---- Refusals ----

// VoicemailField names the form field a refusal belongs to.
export type VoicemailField = "notifyEmail" | "maxMessages" | "maxMessageSeconds" | "pin" | "retentionDays" | "emailLinkDays" | "reason";

// VoicemailRefusal is a refused change: its message is console copy (a
// documented text or the generic text for the error's kind), safe to show
// where the user acted.
export class VoicemailRefusal extends Error {
  readonly field: VoicemailField | null;

  constructor(message: string, field: VoicemailField | null) {
    super(message);
    this.name = "VoicemailRefusal";
    this.field = field;
  }
}

// documentedRefusals is the ONE table of the refusal texts the frozen 1.0c
// and 4.0c contracts document (docs/API.md, pbx.proto; LLD-03 §3.4 item 7),
// keyed by the Connect code (as its console kind) and the exact text.
// Anything not matched here gets the generic copy for its kind, never the raw text.
export const documentedRefusals: readonly { kind: ApiErrorKind; text: string; field: VoicemailField | null }[] = [
  { kind: "invalid", text: "Between 10 and 600 seconds", field: "maxMessageSeconds" },
  { kind: "invalid", text: "Between 10 and 1000 messages", field: "maxMessages" },
  { kind: "invalid", text: "Enter a valid email address", field: "notifyEmail" },
  { kind: "invalid", text: "Use 4–10 digits that are not easy to guess", field: "pin" },
  { kind: "invalid", text: "Keep messages between 7 and 3650 days", field: "retentionDays" },
  { kind: "invalid", text: "Links last between 1 and 30 days", field: "emailLinkDays" },
  { kind: "invalid", text: LISTEN_REASON_REQUIRED_TEXT, field: "reason" },
  { kind: "not-found", text: "Mailbox not found", field: null },
  { kind: "not-found", text: "Voicemail message not found", field: null },
  { kind: "not-found", text: "Greeting not found", field: null },
  { kind: "not-found", text: "No such extension", field: null },
];

function refusal(err: unknown): VoicemailRefusal {
  const { kind, rawMessage } = errorDetail(err);
  const d = documentedRefusals.find((r) => r.kind === kind && r.text === rawMessage);
  return d ? new VoicemailRefusal(d.text, d.field) : new VoicemailRefusal(toApiError(err).message, null);
}

async function refuse<T>(call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (err) {
    throw refusal(err);
  }
}

// ---- Reads ----

function useTenantId(): string {
  return useSession().access?.tenantId ?? "";
}

// useOwnedMailboxes reads the mailboxes of the extensions the caller owns
// (owned_only). Only call it for a member with pbx.self.voicemail.
export function useOwnedMailboxes(enabled: boolean) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<MailboxView[], ApiError>({
    queryKey: ["mailboxes", tenantId, "owned"],
    queryFn: () => callApi(async () => (await pbx.listMailboxes({ tenantId, ownedOnly: true, limit: 200 })).mailboxes.map(toView)),
    enabled: enabled && tenantId !== "",
  });
}

// useMailboxes reads one page of the tenant's mailboxes, ordered by number
// (pbx.voicemail.read_any); enabled false reads nothing (the Queues screen
// needs them for administrators only).
export function useMailboxes(offset: number, limit: number, enabled = true) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<MailboxView[], ApiError>({
    queryKey: ["mailboxes", tenantId, "all", offset, limit],
    queryFn: () => callApi(async () => (await pbx.listMailboxes({ tenantId, offset, limit })).mailboxes.map(toView)),
    enabled: enabled && tenantId !== "",
  });
}

// useVoicemailMessages lists messages in one mailbox folder (pbx-voicemail 4.5).
export function useVoicemailMessages(mailboxId: string, folder: VoicemailFolderView, enabled = true) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<VoicemailMessageView[], ApiError>({
    queryKey: ["voicemails", tenantId, mailboxId, folder],
    queryFn: () =>
      callApi(async () =>
        (await pbx.listVoicemails({ tenantId, mailboxId, folder: toWireFolder(folder), limit: 100 })).messages.map(toMessageView),
      ),
    enabled: enabled && tenantId !== "" && mailboxId !== "",
  });
}

// useVoicemailMessage loads a single message for /voicemail/:id deep links.
export function useVoicemailMessage(messageId: string) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<VoicemailMessageView, ApiError>({
    queryKey: ["voicemail", tenantId, messageId],
    queryFn: () =>
      callApi(async () => {
        const res = await pbx.getVoicemail({ tenantId, messageId });
        if (!res.message) throw new Error("Voicemail message not found");
        return toMessageView(res.message);
      }),
    enabled: tenantId !== "" && messageId !== "",
  });
}

// useVoicemailSettings reads the tenant's voicemail settings.
export function useVoicemailSettings() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<VoicemailSettings, ApiError>({
    queryKey: ["voicemail-settings", tenantId],
    queryFn: () =>
      callApi(async () => {
        const s = (await pbx.getVoicemailSettings({ tenantId })).settings;
        return { retentionDays: s?.retentionDays ?? 0, emailLinkDays: s?.emailLinkDays ?? 0, requirePinOwnDevice: s?.requirePinOwnDevice ?? false };
      }),
    enabled: tenantId !== "",
  });
}

// useOffersVoicemail says whether to offer Voicemail in the navigation: to
// administrators, and to members with pbx.self.voicemail who own an
// extension (design D10).
export function useOffersVoicemail(): boolean {
  const { administersVoicemail, selfVoicemail } = usePermissions();
  const owned = useOwnedMailboxes(selfVoicemail && !administersVoicemail);
  return administersVoicemail || (owned.data?.length ?? 0) > 0;
}

// ---- Changes ----

export function useVoicemailChanges() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  // keep puts the server's answer into every cached mailbox list, so the
  // screens show what was saved without another read.
  const keep = (x: WireMailbox | undefined) => {
    if (!x) return;
    const view = toView(x);
    queryClient.setQueriesData<MailboxView[]>({ queryKey: ["mailboxes", tenantId] }, (list) => list?.map((y) => (y.id === view.id ? view : y)));
  };
  const update = useMutation<void, VoicemailRefusal, { id: string; patch: MailboxPatch }>({
    mutationFn: ({ id, patch }) => refuse(async () => keep((await pbx.updateMailbox({ tenantId, mailboxId: id, ...patch })).mailbox)),
  });
  const setPin = useMutation<void, VoicemailRefusal, { extensionId: string; pin: string }>({
    mutationFn: ({ extensionId, pin }) => refuse(async () => keep((await pbx.setPhonePin({ tenantId, extensionId, pin })).mailbox)),
  });
  const saveSettings = useMutation<void, VoicemailRefusal, VoicemailSettings>({
    mutationFn: (s) =>
      refuse(async () => {
        await pbx.updateVoicemailSettings({ tenantId, settings: create(VoicemailSettingsSchema, s) });
        await queryClient.invalidateQueries({ queryKey: ["voicemail-settings", tenantId] });
      }),
  });
  const deleteGreeting = useMutation<void, VoicemailRefusal, { mailboxId: string; kind: GreetingKind }>({
    mutationFn: ({ mailboxId, kind }) =>
      refuse(async () => {
        await pbx.deleteMailboxGreeting({ tenantId, mailboxId, kind: wireGreetingKinds[kind] });
        queryClient.setQueriesData<MailboxView[]>({ queryKey: ["mailboxes", tenantId] }, (list) =>
          list?.map((y) => (y.id === mailboxId ? { ...y, greetings: { ...y.greetings, [kind]: false } } : y)),
        );
      }),
  });
  return {
    update: update.mutateAsync,
    setPin: setPin.mutateAsync,
    saveSettings: saveSettings.mutateAsync,
    deleteGreeting: deleteGreeting.mutateAsync,
  };
}

export function useVoicemailMessageActions() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();

  const invalidateMessages = async () => {
    await queryClient.invalidateQueries({ queryKey: ["voicemails", tenantId] });
    await queryClient.invalidateQueries({ queryKey: ["voicemail", tenantId] });
    await queryClient.invalidateQueries({ queryKey: ["mailboxes", tenantId] });
  };

  const mintPlaybackUrl = useMutation<PlaybackGrant, VoicemailRefusal, { messageId: string; reason?: string }>({
    mutationFn: ({ messageId, reason }) =>
      refuse(async () => {
        const res = await pbx.getVoicemailPlaybackURL({
          tenantId,
          messageId,
          ...(reason !== undefined ? { reason } : {}),
        });
        return { url: res.url, expiresAt: dateOrNull(res.expiresAt) };
      }),
  });

  const markMessages = useMutation<void, VoicemailRefusal, { messageIds: string[]; folder: VoicemailFolderView }>({
    mutationFn: ({ messageIds, folder }) =>
      refuse(async () => {
        await pbx.markVoicemail({ tenantId, messageIds, folder: toWireFolder(folder) });
        await invalidateMessages();
      }),
  });

  const deleteMessages = useMutation<void, VoicemailRefusal, { messageIds: string[] }>({
    mutationFn: ({ messageIds }) =>
      refuse(async () => {
        await pbx.deleteVoicemail({ tenantId, messageIds });
        await invalidateMessages();
      }),
  });

  return {
    mintPlaybackUrl: mintPlaybackUrl.mutateAsync,
    markMessages: markMessages.mutateAsync,
    deleteMessages: deleteMessages.mutateAsync,
  };
}

// asRefusal is whatever a change threw, as a refusal a form can show.
export function asRefusal(err: unknown): VoicemailRefusal {
  return err instanceof VoicemailRefusal ? err : refusal(err);
}
