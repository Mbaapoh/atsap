import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { PbxService, VoicemailGreetingKind } from "../../api/gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "../../api/mocks/agent";
import { mailboxExtensionIds, mailboxFixtures, voicemailHandlersAs, voicemailRefusalTexts as t } from "../../api/mocks/voicemail";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

// pbx-voicemail task 1.5 (coverage.md, "Every extension has a mailbox
// configured through the public API" and "A phone PIN protects each
// mailbox"): the owner's mailbox settings on /voicemail, against the frozen
// 1.0c contract answered by api/mocks/voicemail.ts as 1001's owner.
//
// UI contract the tests drive:
// - "My mailbox" (a region) names the mailbox ("1001 · Ana Ndip"), with a
//   "Mailbox" chooser when the person owns several.
// - "Notify email" with "Save notify email"; only notify_email is sent.
// - "Phone PIN" says "PIN set", "No PIN set" or "PIN locked"; "Set phone
//   PIN" opens a dialog with "New PIN" and "Enter the PIN again".
// - A refusal stays in the open dialog or form, on the field it names, in
//   the contract's documented words, never in the server's other words.

const m = PbxService.method;
const owner = () => signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] });

async function openMyMailbox() {
  server.use(...voicemailHandlersAs("owner"));
  renderApp(routes, "/voicemail", owner());
  expect(await screen.findByRole("heading", { level: 1, name: "Voicemail" })).toBeInTheDocument();
  const mine = await screen.findByRole("region", { name: "My mailbox" });
  await within(mine).findByText("1001 · Ana Ndip");
  return { user: userEvent.setup(), mine };
}

describe("the owner's mailbox settings", () => {
  it("saves the notify email and shows what the server returned", async () => {
    let sent: { enabled?: boolean; notifyEmail?: string; maxMessages?: number; maxMessageSeconds?: number } | undefined;
    const { user, mine } = await openMyMailbox();
    server.use(
      pbxHandler(m.updateMailbox, (req) => {
        sent = req;
        // The server normalises the address; the field shows its answer.
        return { mailbox: { ...mailboxFixtures.ana, notifyEmail: "ana@acme.test" } };
      }),
    );
    const email = within(mine).getByLabelText("Notify email");
    expect(email).toHaveValue("");
    await user.type(email, " Ana@Acme.test ");
    await user.click(within(mine).getByRole("button", { name: "Save notify email" }));
    expect(await screen.findByText("Notify email saved.")).toBeInTheDocument();
    expect(within(mine).getByLabelText("Notify email")).toHaveValue("ana@acme.test");
    // The owner sends notify_email alone: the limits are not theirs (D9).
    expect(sent).toMatchObject({ notifyEmail: "Ana@Acme.test" });
    expect(sent?.enabled).toBeUndefined();
    expect(sent?.maxMessages).toBeUndefined();
    expect(sent?.maxMessageSeconds).toBeUndefined();
  });

  it("clears the notify email with an empty value", async () => {
    let sent: string | undefined;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.listMailboxes, () => ({ mailboxes: [{ ...mailboxFixtures.ana, notifyEmail: "old@acme.test" }] })),
      pbxHandler(m.updateMailbox, (req) => {
        sent = req.notifyEmail;
        return { mailbox: { ...mailboxFixtures.ana, notifyEmail: "" } };
      }),
    );
    renderApp(routes, "/voicemail", owner());
    const mine = await screen.findByRole("region", { name: "My mailbox" });
    const email = await within(mine).findByLabelText("Notify email");
    await waitFor(() => expect(email).toHaveValue("old@acme.test"));
    const user = userEvent.setup();
    await user.clear(email);
    await user.click(within(mine).getByRole("button", { name: "Save notify email" }));
    await waitFor(() => expect(sent).toBe(""));
  });

  it("shows an invalid notify email on the field in the documented words", async () => {
    const { user, mine } = await openMyMailbox();
    await user.type(within(mine).getByLabelText("Notify email"), "not-an-address");
    await user.click(within(mine).getByRole("button", { name: "Save notify email" }));
    const email = within(mine).getByLabelText("Notify email");
    await waitFor(() => expect(email).toHaveAccessibleDescription(new RegExp(t.email)));
    expect(email).toHaveAttribute("aria-invalid", "true");
    // Typing again clears the refusal.
    await user.type(email, "x");
    expect(email).not.toHaveAttribute("aria-invalid");
  });

  it("shows a refusal the contract does not document in console words only", async () => {
    const { user, mine } = await openMyMailbox();
    server.use(pbxHandler(m.updateMailbox, () => new ConnectRefusal("permission_denied", "pq: role atsapbx_app denied")));
    await user.click(within(mine).getByRole("button", { name: "Save notify email" }));
    expect(await within(mine).findByRole("alert")).toHaveTextContent("You do not have permission to do this.");
    expect(mine).not.toHaveTextContent("atsapbx_app");
  });

  it("shows which greetings are recorded and that a PIN is set", async () => {
    const { mine } = await openMyMailbox();
    expect(within(mine).getByText("PIN set")).toBeInTheDocument();
    expect(within(mine).getByText("Unavailable, Name")).toBeInTheDocument();
    expect(within(mine).getByText("2 new, 1 saved")).toBeInTheDocument();
  });

  it("shows the PIN as locked", async () => {
    server.use(...voicemailHandlersAs("owner"));
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [{ ...mailboxFixtures.ana, pinLocked: true, greetings: undefined }] })));
    renderApp(routes, "/voicemail", owner());
    const mine = await screen.findByRole("region", { name: "My mailbox" });
    expect(await within(mine).findByText("PIN locked")).toBeInTheDocument();
    expect(within(mine).getByText(/unlocks after 15 minutes/)).toBeInTheDocument();
    expect(within(mine).getByText("None")).toBeInTheDocument();
  });

  it("sets a PIN entered twice and shows it set from the server's answer", async () => {
    let sent: { extensionId: string; pin: string } | undefined;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.listMailboxes, () => ({ mailboxes: [{ ...mailboxFixtures.ana, pinSet: false }] })),
      pbxHandler(m.setPhonePin, (req) => {
        sent = req;
        return { mailbox: { ...mailboxFixtures.ana, pinSet: true } };
      }),
    );
    renderApp(routes, "/voicemail", owner());
    const mine = await screen.findByRole("region", { name: "My mailbox" });
    expect(await within(mine).findByText("No PIN set")).toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(within(mine).getByRole("button", { name: "Set phone PIN" }));
    const dialog = await screen.findByRole("dialog", { name: "Set phone PIN for 1001" });
    const pin = within(dialog).getByLabelText("New PIN");
    // Never shown: the PIN fields are password inputs.
    expect(pin).toHaveAttribute("type", "password");
    await user.type(pin, "4071");
    await user.type(within(dialog).getByLabelText("Enter the PIN again"), "4071");
    await user.click(within(dialog).getByRole("button", { name: "Save PIN" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toMatchObject({ extensionId: mailboxExtensionIds.ana, pin: "4071" });
    expect(await screen.findByText("Phone PIN saved.")).toBeInTheDocument();
    expect(within(mine).getByText("PIN set")).toBeInTheDocument();
  });

  it("refuses two different PINs without sending either", async () => {
    let calls = 0;
    const { user, mine } = await openMyMailbox();
    server.use(pbxHandler(m.setPhonePin, () => { calls++; return { mailbox: mailboxFixtures.ana }; }));
    await user.click(within(mine).getByRole("button", { name: "Set phone PIN" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("New PIN"), "4071");
    await user.type(within(dialog).getByLabelText("Enter the PIN again"), "4072");
    await user.click(within(dialog).getByRole("button", { name: "Save PIN" }));
    expect(within(dialog).getByLabelText("Enter the PIN again")).toHaveAccessibleDescription(/The PINs do not match/);
    expect(calls).toBe(0);
    // Escape closes the dialog, and nothing typed is kept.
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.click(within(mine).getByRole("button", { name: "Set phone PIN" }));
    expect(within(await screen.findByRole("dialog")).getByLabelText("New PIN")).toHaveValue("");
  });

  it(`shows '${t.easyPin}' in the PIN dialog`, async () => {
    const { user, mine } = await openMyMailbox();
    await user.click(within(mine).getByRole("button", { name: "Set phone PIN" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("New PIN"), "1234");
    await user.type(within(dialog).getByLabelText("Enter the PIN again"), "1234");
    await user.click(within(dialog).getByRole("button", { name: "Save PIN" }));
    const pin = within(dialog).getByLabelText("New PIN");
    await waitFor(() => expect(pin).toHaveAccessibleDescription(new RegExp(t.easyPin)));
    // The dialog stays open; Cancel closes it with nothing saved.
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(within(mine).getByText("PIN set")).toBeInTheDocument();
  });

  it("shows a missing extension in the dialog in the documented words", async () => {
    const { user, mine } = await openMyMailbox();
    server.use(pbxHandler(m.setPhonePin, () => new ConnectRefusal("not_found", t.noSuchExtension)));
    await user.click(within(mine).getByRole("button", { name: "Set phone PIN" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("New PIN"), "4071");
    await user.type(within(dialog).getByLabelText("Enter the PIN again"), "4071");
    await user.click(within(dialog).getByRole("button", { name: "Save PIN" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(t.noSuchExtension);
  });

  it("offers a chooser when the person owns several mailboxes", async () => {
    server.use(...voicemailHandlersAs("owner"));
    const second = { ...mailboxFixtures.ben, ownerPrincipalId: tenantA.principalId, ownerDisplayName: "Ana Ndip" };
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [mailboxFixtures.ana, second] })));
    renderApp(routes, "/voicemail", owner());
    const mine = await screen.findByRole("region", { name: "My mailbox" });
    const chooser = await within(mine).findByLabelText("Mailbox");
    expect(within(mine).getByText("1001 · Ana Ndip")).toBeInTheDocument();
    await userEvent.setup().selectOptions(chooser, "1002");
    expect(within(mine).getByText("1002 · Ben Tabi")).toBeInTheDocument();
    expect(within(mine).getByLabelText("Notify email")).toHaveValue("ben@example.com");
    expect(within(mine).getByText("PIN locked")).toBeInTheDocument();
  });

  it("does not show the administrator's list or settings to an owner", async () => {
    await openMyMailbox();
    expect(screen.queryByRole("region", { name: "Mailboxes" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Voicemail settings" })).not.toBeInTheDocument();
  });

  it("says so when the mailbox cannot be loaded", async () => {
    server.use(...voicemailHandlersAs("owner"));
    server.use(pbxHandler(m.listMailboxes, () => new ConnectRefusal("failed_precondition", "db down")));
    renderApp(routes, "/voicemail", owner());
    expect(await screen.findByRole("alert")).toHaveTextContent("Your mailbox could not be loaded");
  });

  it("flags the temporary greeting as overriding and deletes it", async () => {
    let deleted: { mailboxId: string; kind: VoicemailGreetingKind } | undefined;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.listMailboxes, () => ({
        mailboxes: [{ ...mailboxFixtures.ana, greetings: { ...mailboxFixtures.ana.greetings!, unavailable: true, temporary: true } }],
      })),
      pbxHandler(m.deleteMailboxGreeting, (req) => {
        deleted = { mailboxId: req.mailboxId, kind: req.kind };
        return {};
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", owner());

    const mine = await screen.findByRole("region", { name: "My mailbox" });
    expect(await within(mine).findByText(/Temporary greeting is active and overrides all other greetings/)).toBeInTheDocument();
    expect(within(mine).getByText("Temporary (overrides other greetings)")).toBeInTheDocument();

    await user.click(within(mine).getByRole("button", { name: "Delete Temporary greeting" }));
    const dialog = await screen.findByRole("dialog", { name: "Delete Temporary greeting?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete greeting" }));

    await waitFor(() => expect(deleted).toEqual({ mailboxId: mailboxFixtures.ana.mailboxId, kind: VoicemailGreetingKind.TEMPORARY }));
    expect(await screen.findByText("Temporary greeting deleted.")).toBeInTheDocument();
    expect(within(mine).queryByText(/Temporary greeting is active/)).not.toBeInTheDocument();

    // Cancel and error paths on remaining Unavailable greeting.
    await user.click(within(mine).getByRole("button", { name: "Delete Unavailable greeting" }));
    const cancelDlg = await screen.findByRole("dialog", { name: "Delete Unavailable greeting?" });
    await user.click(within(cancelDlg).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    server.use(pbxHandler(m.deleteMailboxGreeting, () => new ConnectRefusal("not_found", t.greetingNotFound)));
    await user.click(within(mine).getByRole("button", { name: "Delete Unavailable greeting" }));
    const errDlg = await screen.findByRole("dialog", { name: "Delete Unavailable greeting?" });
    await user.click(within(errDlg).getByRole("button", { name: "Delete greeting" }));
    expect(await within(mine).findByRole("alert")).toHaveTextContent(t.greetingNotFound);
  });
});
