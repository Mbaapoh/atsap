import { create } from "@bufbuild/protobuf";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, toApiError, type ApiError, type ApiErrorKind } from "../../api/errors";
import { VoicemailSettingsSchema, type Mailbox as WireMailbox } from "../../api/gen/atsapbx/v1/pbx_pb";
import { useSession } from "../auth/adapter";
import { usePermissions } from "../auth/permissions";

// The voicemail feature adapter (pbx-voicemail task 1.5, the frozen 1.0c
// contract): mailboxes and the tenant's voicemail settings as view models,
// and every refusal as console copy. The server's text is compared against
// the fixed texts the contract documents and shown from this file, never
// rendered as sent. No PIN ever comes back: only whether one is set or
// locked.

export type PinState = "set" | "unset" | "locked";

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

// ---- Refusals ----

// VoicemailField names the form field a refusal belongs to.
export type VoicemailField = "notifyEmail" | "maxMessages" | "maxMessageSeconds" | "pin" | "retentionDays" | "emailLinkDays";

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
// contract documents (docs/API.md, pbx.proto; LLD-03 §3.4 item 7), keyed by
// the Connect code (as its console kind) and the exact text. Anything not
// matched here gets the generic copy for its kind, never the raw text.
export const documentedRefusals: readonly { kind: ApiErrorKind; text: string; field: VoicemailField | null }[] = [
  { kind: "invalid", text: "Between 10 and 600 seconds", field: "maxMessageSeconds" },
  { kind: "invalid", text: "Between 10 and 1000 messages", field: "maxMessages" },
  { kind: "invalid", text: "Enter a valid email address", field: "notifyEmail" },
  { kind: "invalid", text: "Use 4–10 digits that are not easy to guess", field: "pin" },
  { kind: "invalid", text: "Keep messages between 7 and 3650 days", field: "retentionDays" },
  { kind: "invalid", text: "Links last between 1 and 30 days", field: "emailLinkDays" },
  { kind: "not-found", text: "Mailbox not found", field: null },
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
  return { update: update.mutateAsync, setPin: setPin.mutateAsync, saveSettings: saveSettings.mutateAsync };
}

// asRefusal is whatever a change threw, as a refusal a form can show.
export function asRefusal(err: unknown): VoicemailRefusal {
  return err instanceof VoicemailRefusal ? err : refusal(err);
}
