import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "../../api/mocks/agent";
import { defaultVoicemailSettings, mailboxExtensionIds, mailboxFixtures, mailboxIds, voicemailRefusalTexts as t } from "../../api/mocks/voicemail";
import { routes } from "../../app/routes";
import { PAGE_SIZE } from "../../components/Pager";
import { server } from "../../test/msw";
import { renderApp } from "../../test/session";

// pbx-voicemail task 1.5 (coverage.md, "Every extension has a mailbox
// configured through the public API" and "A phone PIN protects each
// mailbox"): the administrator's mailbox list, its edit dialog, the PIN
// reset and the Voicemail settings dialog, against the frozen 1.0c contract
// answered by api/mocks/voicemail.ts as an administrator who owns 1001.
//
// UI contract the tests drive:
// - "Mailboxes" (a region) holds the table "Mailboxes of this tenant":
//   number, name, owner, new, saved, state, limits and phone PIN; each row
//   has "Edit <number>" and "Set PIN for <number>".
// - "Edit mailbox <number>": "Mailbox enabled", "Notify email", "Maximum
//   messages", "Maximum message length (seconds)", "Save mailbox".
// - The page header's "Voicemail settings" opens a dialog: "Keep messages
//   for (days)", "Message links last (days)", "Ask for the PIN on the
//   mailbox's own phone", "Save settings".
// - Refusals stay in the open dialog, on the field they name.

const m = PbxService.method;

async function openAdmin() {
  renderApp(routes, "/voicemail");
  expect(await screen.findByRole("heading", { level: 1, name: "Voicemail" })).toBeInTheDocument();
  const region = await screen.findByRole("region", { name: "Mailboxes" });
  const table = await within(region).findByRole("table", { name: "Mailboxes of this tenant" });
  return { user: userEvent.setup(), region, table };
}

const rowOf = (table: HTMLElement, number: string) => within(within(table).getByRole("row", { name: new RegExp(`^${number}`) }));

async function openEdit(user: UserEvent, table: HTMLElement, number: string) {
  await user.click(rowOf(table, number).getByRole("button", { name: `Edit ${number}` }));
  return screen.findByRole("dialog", { name: `Edit mailbox ${number}` });
}

describe("the administrator's mailboxes", () => {
  it("lists every mailbox with its owner, counts, state, limits and PIN", async () => {
    const { table } = await openAdmin();
    const ana = rowOf(table, "1001");
    expect(ana.getByText("Ana Ndip", { selector: "td:nth-child(3)" })).toBeInTheDocument();
    expect(ana.getByText("2", { selector: "td:nth-child(4)" })).toBeInTheDocument();
    expect(ana.getByText("1", { selector: "td:nth-child(5)" })).toBeInTheDocument();
    expect(ana.getByText("100 messages, 180 s")).toBeInTheDocument();
    expect(ana.getByText("Set")).toBeInTheDocument();
    const ben = rowOf(table, "1002");
    expect(ben.getByText("0", { selector: "td:nth-child(4)" })).toBeInTheDocument();
    expect(ben.getByText("4", { selector: "td:nth-child(5)" })).toBeInTheDocument();
    expect(ben.getByText("Locked")).toBeInTheDocument();
    expect(ben.getByText("50 messages, 180 s")).toBeInTheDocument();
    const lobby = rowOf(table, "1003");
    expect(lobby.getByText("Unassigned")).toBeInTheDocument();
    expect(lobby.getByText("Disabled")).toBeInTheDocument();
    expect(lobby.getByText("Not set")).toBeInTheDocument();
  });

  it("also shows the administrator's own mailbox settings", async () => {
    await openAdmin();
    const mine = screen.getByRole("region", { name: "My mailbox" });
    expect(await within(mine).findByText("1001 · Ana Ndip")).toBeInTheDocument();
  });

  it("edits a mailbox's limits and state and shows the server's answer in the list", async () => {
    let sent: { mailboxId: string; enabled?: boolean; notifyEmail?: string; maxMessages?: number; maxMessageSeconds?: number } | undefined;
    server.use(
      pbxHandler(m.updateMailbox, (req) => {
        sent = req;
        return { mailbox: { ...mailboxFixtures.lobby, enabled: req.enabled ?? false, maxMessages: req.maxMessages ?? 0, maxMessageSeconds: req.maxMessageSeconds ?? 0, notifyEmail: req.notifyEmail ?? "" } };
      }),
    );
    const { user, table } = await openAdmin();
    const dialog = await openEdit(user, table, "1003");
    const enabled = within(dialog).getByLabelText("Mailbox enabled");
    expect(enabled).not.toBeChecked();
    await user.click(enabled);
    await user.type(within(dialog).getByLabelText("Notify email"), "desk@acme.test");
    const max = within(dialog).getByLabelText("Maximum messages");
    expect(max).toHaveValue(100);
    await user.clear(max);
    await user.type(max, "200");
    const seconds = within(dialog).getByLabelText("Maximum message length (seconds)");
    await user.clear(seconds);
    await user.type(seconds, "300");
    await user.click(within(dialog).getByRole("button", { name: "Save mailbox" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toMatchObject({ mailboxId: mailboxIds.lobby, enabled: true, notifyEmail: "desk@acme.test", maxMessages: 200, maxMessageSeconds: 300 });
    expect(await screen.findByText("Mailbox 1003 saved.")).toBeInTheDocument();
    expect(rowOf(table, "1003").getByText("200 messages, 300 s")).toBeInTheDocument();
    expect(rowOf(table, "1003").getByText("Enabled")).toBeInTheDocument();
  });

  it(`keeps the dialog open with '${t.messageSeconds}'`, async () => {
    const { user, table } = await openAdmin();
    const dialog = await openEdit(user, table, "1001");
    const seconds = within(dialog).getByLabelText("Maximum message length (seconds)");
    await user.clear(seconds);
    await user.type(seconds, "5");
    await user.click(within(dialog).getByRole("button", { name: "Save mailbox" }));
    await waitFor(() => expect(seconds).toHaveAccessibleDescription(new RegExp(t.messageSeconds)));
    expect(seconds).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Edit mailbox 1001" })).toBeInTheDocument();
    // Nothing changed in the list.
    expect(rowOf(table, "1001").getByText("100 messages, 180 s")).toBeInTheDocument();
  });

  it(`shows '${t.messageCount}' on the messages field`, async () => {
    const { user, table } = await openAdmin();
    const dialog = await openEdit(user, table, "1001");
    const max = within(dialog).getByLabelText("Maximum messages");
    await user.clear(max);
    await user.type(max, "1001");
    await user.click(within(dialog).getByRole("button", { name: "Save mailbox" }));
    await waitFor(() => expect(max).toHaveAccessibleDescription(new RegExp(t.messageCount)));
  });

  it(`shows '${t.mailboxNotFound}' in the dialog when the mailbox went away`, async () => {
    server.use(pbxHandler(m.updateMailbox, () => new ConnectRefusal("not_found", t.mailboxNotFound)));
    const { user, table } = await openAdmin();
    const dialog = await openEdit(user, table, "1002");
    await user.click(within(dialog).getByRole("button", { name: "Save mailbox" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(t.mailboxNotFound);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("closes the edit dialog on Escape with nothing saved", async () => {
    let calls = 0;
    server.use(pbxHandler(m.updateMailbox, () => { calls++; return { mailbox: mailboxFixtures.ana }; }));
    const { user, table } = await openAdmin();
    const dialog = await openEdit(user, table, "1001");
    await user.type(within(dialog).getByLabelText("Notify email"), "x@acme.test");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls).toBe(0);
    // Focus returns to the row's Edit button.
    expect(rowOf(table, "1001").getByRole("button", { name: "Edit 1001" })).toHaveFocus();
  });

  it("resets a locked PIN and shows it set and unlocked", async () => {
    let sent: { extensionId: string; pin: string } | undefined;
    server.use(
      pbxHandler(m.setPhonePin, (req) => {
        sent = req;
        return { mailbox: { ...mailboxFixtures.ben, pinSet: true, pinLocked: false } };
      }),
    );
    const { user, table } = await openAdmin();
    expect(rowOf(table, "1002").getByText("Locked")).toBeInTheDocument();
    await user.click(rowOf(table, "1002").getByRole("button", { name: "Set PIN for 1002" }));
    const dialog = await screen.findByRole("dialog", { name: "Set phone PIN for 1002" });
    expect(within(dialog).getByText(/clears the lock/)).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("New PIN"), "583920");
    await user.type(within(dialog).getByLabelText("Enter the PIN again"), "583920");
    await user.click(within(dialog).getByRole("button", { name: "Save PIN" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toMatchObject({ extensionId: mailboxExtensionIds.ben, pin: "583920" });
    expect(rowOf(table, "1002").getByText("Set")).toBeInTheDocument();
    expect(rowOf(table, "1002").queryByText("Locked")).not.toBeInTheDocument();
  });

  it("pages through a long list", async () => {
    const offsets: number[] = [];
    server.use(
      pbxHandler(m.listMailboxes, (req) => {
        if (req.ownedOnly) return { mailboxes: [mailboxFixtures.ana] };
        offsets.push(req.offset);
        const full = Array.from({ length: PAGE_SIZE }, (_, i) => ({ ...mailboxFixtures.lobby, mailboxId: `mb-${String(i)}`, extensionNumber: String(2000 + i) }));
        return { mailboxes: req.offset === 0 ? full : [mailboxFixtures.ben] };
      }),
    );
    const { user, region } = await openAdmin();
    await user.click(within(region).getByRole("button", { name: "Next" }));
    expect(await within(region).findByRole("row", { name: /^1002/ })).toBeInTheDocument();
    expect(offsets).toEqual([0, PAGE_SIZE]);
  });

  it("says so when the list cannot be loaded", async () => {
    server.use(
      pbxHandler(m.listMailboxes, (req) => (req.ownedOnly ? { mailboxes: [] } : new ConnectRefusal("failed_precondition", "db down"))),
    );
    renderApp(routes, "/voicemail");
    expect(await screen.findByRole("alert")).toHaveTextContent("Mailboxes could not be loaded");
    // An administrator who owns no extension has no "My mailbox".
    expect(screen.queryByRole("region", { name: "My mailbox" })).not.toBeInTheDocument();
  });
});

describe("the Voicemail settings dialog", () => {
  async function openSettings() {
    const { user } = await openAdmin();
    await user.click(screen.getByRole("button", { name: "Voicemail settings" }));
    const dialog = await screen.findByRole("dialog", { name: "Voicemail settings" });
    await waitFor(() => expect(within(dialog).getByLabelText("Keep messages for (days)")).toHaveValue(defaultVoicemailSettings.retentionDays));
    return { user, dialog };
  }

  it("reads the settings and replaces them whole", async () => {
    let sent: { retentionDays: number; emailLinkDays: number; requirePinOwnDevice: boolean } | undefined;
    server.use(
      pbxHandler(m.updateVoicemailSettings, (req) => {
        sent = req.settings;
        return { settings: req.settings };
      }),
    );
    const { user, dialog } = await openSettings();
    expect(within(dialog).getByLabelText("Message links last (days)")).toHaveValue(7);
    const pinOwn = within(dialog).getByLabelText("Ask for the PIN on the mailbox's own phone");
    expect(pinOwn).toBeChecked();
    const keep = within(dialog).getByLabelText("Keep messages for (days)");
    await user.clear(keep);
    await user.type(keep, "90");
    await user.click(pinOwn);
    await user.click(within(dialog).getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toMatchObject({ retentionDays: 90, emailLinkDays: 7, requirePinOwnDevice: false });
    expect(await screen.findByText("Voicemail settings saved.")).toBeInTheDocument();
  });

  it(`keeps the dialog open with '${t.retention}'`, async () => {
    const { user, dialog } = await openSettings();
    const keep = within(dialog).getByLabelText("Keep messages for (days)");
    await user.clear(keep);
    await user.type(keep, "3");
    await user.click(within(dialog).getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(keep).toHaveAccessibleDescription(new RegExp(t.retention)));
    expect(keep).toHaveFocus();
  });

  it(`shows '${t.linkDays}' on the links field`, async () => {
    const { user, dialog } = await openSettings();
    const links = within(dialog).getByLabelText("Message links last (days)");
    await user.clear(links);
    await user.type(links, "31");
    await user.click(within(dialog).getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(links).toHaveAccessibleDescription(new RegExp(t.linkDays)));
    // Changing the field clears its refusal.
    await user.type(links, "0");
    expect(links).not.toHaveAttribute("aria-invalid");
  });

  it("says so when the settings cannot be read", async () => {
    server.use(pbxHandler(m.getVoicemailSettings, () => new ConnectRefusal("permission_denied", "no")));
    const { user } = await openAdmin();
    await user.click(screen.getByRole("button", { name: "Voicemail settings" }));
    const dialog = await screen.findByRole("dialog", { name: "Voicemail settings" });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("The settings could not be loaded");
    expect(within(dialog).queryByRole("button", { name: "Save settings" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("closes the settings dialog on Escape without saving", async () => {
    let calls = 0;
    server.use(pbxHandler(m.updateVoicemailSettings, () => { calls++; return { settings: defaultVoicemailSettings }; }));
    const { user } = await openSettings();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls).toBe(0);
  });
});
