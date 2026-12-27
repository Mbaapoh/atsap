import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, expectTypeOf, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import type { Mailbox, MailboxGreetings, VoicemailSettings } from "../gen/atsapbx/v1/pbx_pb";
import { createApiTransport } from "../transport";
import {
  defaultVoicemailSettings,
  isEasyPin,
  mailboxExtensionIds,
  mailboxFixtures,
  mailboxIds,
  voicemailCallerPrincipalId,
  voicemailHandlersAs,
  voicemailRefusalTexts as t,
} from "./voicemail";

// The voicemail mocks answer the generated client exactly as the 1.0c
// contract says, so the Voicemail screens can be built on them before
// task 1.4.
const pbx = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" })).pbx;

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );
const codeOf = (err: unknown) => (err instanceof ConnectError ? err.code : undefined);
const messageOf = (err: unknown) => (err instanceof ConnectError ? err.rawMessage : undefined);

const asOwner = () => server.use(...voicemailHandlersAs("owner"));

describe("voicemail contract mocks", () => {
  it("are typed by the generated messages, and no field carries the PIN, a hash, media or an endpoint", () => {
    expectTypeOf(mailboxFixtures.ana).toEqualTypeOf<Mailbox>();
    expectTypeOf(defaultVoicemailSettings).toEqualTypeOf<VoicemailSettings>();
    expectTypeOf<Mailbox["greetings"]>().toEqualTypeOf<MailboxGreetings | undefined>();
    expectTypeOf<Mailbox["pinSet"]>().toEqualTypeOf<boolean>();
    expectTypeOf<Mailbox["pinLocked"]>().toEqualTypeOf<boolean>();
    for (const x of Object.values(mailboxFixtures)) {
      for (const key of Object.keys(x)) {
        expect(key).not.toMatch(/^pin$|hash|media|endpoint|storage|store|path|url|key/i);
      }
    }
  });

  it("list every mailbox by number for an administrator, and only the caller's own when asked", async () => {
    const c = pbx();
    const listed = (await c.listMailboxes({})).mailboxes;
    expect(listed.map((x) => [x.extensionNumber, x.enabled, x.newCount, x.savedCount])).toEqual([
      ["1001", true, 2, 1],
      ["1002", true, 0, 4],
      ["1003", false, 0, 0],
    ]);
    expect(listed[1]).toMatchObject({ pinSet: true, pinLocked: true, ownerDisplayName: "Ben Tabi", greetings: { temporary: true, busy: true } });
    const own = (await c.listMailboxes({ ownedOnly: true })).mailboxes;
    expect(own.map((x) => x.ownerPrincipalId)).toEqual([voicemailCallerPrincipalId]);
    expect((await c.listMailboxes({ limit: 1, offset: 1 })).mailboxes.map((x) => x.extensionNumber)).toEqual(["1002"]);
  });

  it("read a mailbox, and answer another one as not found to its owner", async () => {
    const c = pbx();
    expect((await c.getMailbox({ mailboxId: mailboxIds.ben })).mailbox?.notifyEmail).toBe("ben@example.com");
    const missing = await fail(c.getMailbox({ mailboxId: "00000000-0000-4000-8000-00000000dead" }));
    expect(codeOf(missing)).toBe(Code.NotFound);
    expect(messageOf(missing)).toBe(t.mailboxNotFound);

    asOwner();
    expect((await c.listMailboxes({})).mailboxes.map((x) => x.extensionNumber)).toEqual(["1001"]);
    expect((await c.getMailbox({ mailboxId: mailboxIds.ana })).mailbox?.pinSet).toBe(true);
    expect(codeOf(await fail(c.getMailbox({ mailboxId: mailboxIds.ben })))).toBe(Code.NotFound);
  });

  it("update only the fields sent, with the documented range and email refusals", async () => {
    const c = pbx();
    const saved = (await c.updateMailbox({ mailboxId: mailboxIds.ana, maxMessageSeconds: 300 })).mailbox;
    expect(saved).toMatchObject({ maxMessageSeconds: 300, maxMessages: 100, enabled: true, notifyEmail: "" });
    expect((await c.updateMailbox({ mailboxId: mailboxIds.ben, notifyEmail: "" })).mailbox?.notifyEmail).toBe("");

    const short = await fail(c.updateMailbox({ mailboxId: mailboxIds.ana, maxMessageSeconds: 5 }));
    expect(codeOf(short)).toBe(Code.InvalidArgument);
    expect(messageOf(short)).toBe(t.messageSeconds);
    expect(messageOf(await fail(c.updateMailbox({ mailboxId: mailboxIds.ana, maxMessages: 1001 })))).toBe(t.messageCount);
    expect(messageOf(await fail(c.updateMailbox({ mailboxId: mailboxIds.ana, notifyEmail: "not-an-email" })))).toBe(t.email);
    expect(codeOf(await fail(c.updateMailbox({ mailboxId: "00000000-0000-4000-8000-00000000dead", enabled: false })))).toBe(Code.NotFound);
  });

  it("let the owner set the notify email but not the limits", async () => {
    asOwner();
    const c = pbx();
    expect((await c.updateMailbox({ mailboxId: mailboxIds.ana, notifyEmail: "ana@example.com" })).mailbox?.notifyEmail).toBe("ana@example.com");
    expect(codeOf(await fail(c.updateMailbox({ mailboxId: mailboxIds.ana, maxMessages: 200 })))).toBe(Code.PermissionDenied);
    expect(codeOf(await fail(c.updateMailbox({ mailboxId: mailboxIds.ana, enabled: false })))).toBe(Code.PermissionDenied);
  });

  it("set a PIN, refuse an easy one, and reset a locked one as an administrator", async () => {
    const c = pbx();
    const reset = (await c.setPhonePin({ extensionId: mailboxExtensionIds.ben, pin: "480917" })).mailbox;
    expect(reset).toMatchObject({ extensionNumber: "1002", pinSet: true, pinLocked: false });
    for (const pin of ["1234", "0000", "9876", "1002", "123", "12345678901", "12a4"]) {
      const easy = await fail(c.setPhonePin({ extensionId: mailboxExtensionIds.ben, pin }));
      expect([pin, codeOf(easy), messageOf(easy)]).toEqual([pin, Code.InvalidArgument, t.easyPin]);
    }
    const missing = await fail(c.setPhonePin({ extensionId: "00000000-0000-4000-8000-00000000dead", pin: "480917" }));
    expect(codeOf(missing)).toBe(Code.NotFound);
    expect(messageOf(missing)).toBe(t.noSuchExtension);

    asOwner();
    expect((await c.setPhonePin({ extensionId: mailboxExtensionIds.ana, pin: "480917" })).mailbox?.pinSet).toBe(true);
    expect(codeOf(await fail(c.setPhonePin({ extensionId: mailboxExtensionIds.ben, pin: "480917" })))).toBe(Code.PermissionDenied);
  });

  it("apply the documented PIN rule", () => {
    expect(isEasyPin("480917", "1001")).toBe(false);
    expect(isEasyPin("1357", "1001")).toBe(false);
    for (const pin of ["1234", "4321", "7777", "1001", "123", "12345678901", ""]) expect([pin, isEasyPin(pin, "1001")]).toEqual([pin, true]);
  });

  it("read and replace the tenant settings with the documented refusals, for administrators only", async () => {
    const c = pbx();
    expect((await c.getVoicemailSettings({})).settings).toMatchObject({ retentionDays: 180, emailLinkDays: 7, requirePinOwnDevice: true });
    const saved = (await c.updateVoicemailSettings({ settings: { retentionDays: 30, emailLinkDays: 3, requirePinOwnDevice: false } })).settings;
    expect(saved).toMatchObject({ retentionDays: 30, emailLinkDays: 3, requirePinOwnDevice: false });

    const retention = await fail(c.updateVoicemailSettings({ settings: { retentionDays: 3, emailLinkDays: 7 } }));
    expect(codeOf(retention)).toBe(Code.InvalidArgument);
    expect(messageOf(retention)).toBe(t.retention);
    expect(messageOf(await fail(c.updateVoicemailSettings({ settings: { retentionDays: 180, emailLinkDays: 31 } })))).toBe(t.linkDays);
    expect(codeOf(await fail(c.updateVoicemailSettings({})))).toBe(Code.InvalidArgument);

    asOwner();
    expect(codeOf(await fail(c.getVoicemailSettings({})))).toBe(Code.PermissionDenied);
    expect(codeOf(await fail(c.updateVoicemailSettings({ settings: defaultVoicemailSettings })))).toBe(Code.PermissionDenied);
  });
});
