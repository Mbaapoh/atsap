import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { PbxService, VoicemailFolder } from "../../api/gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "../../api/mocks/agent";
import {
  mailboxFixtures,
  voicemailHandlersAs,
  voicemailMessageFixtures,
  voicemailMessageIds,
  voicemailRefusalTexts as t,
} from "../../api/mocks/voicemail";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";
import { CORRUPT_AUDIO_TEXT, EXPIRED_LINK_TEXT, formatCaller, formatDuration } from "./adapter";

// pbx-voicemail tasks 1.5 and 4.5: navigation gating, New/Saved message list,
// inline <audio> player with expiry re-mint and corrupt-audio handling, Save /
// Mark new, Delete confirmation, /voicemail/:id deep link + expiry, and admin
// Listen with reason dialog.

const m = PbxService.method;
const as = (role: string) => signedIn({ memberships: [{ ...tenantA, roles: [role] }] });
const tsOffset = (offsetMs: number) => ({ seconds: BigInt(Math.floor((Date.now() + offsetMs) / 1000)), nanos: 0 });

describe("Voicemail in the navigation", () => {
  it("is not in the navigation without an owned extension", async () => {
    // Later server.use calls win over earlier ones.
    server.use(...voicemailHandlersAs("owner"));
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [] })));
    renderApp(routes, "/voicemail", as("AGENT"));
    // Opening /voicemail says there is no mailbox for them.
    expect(await screen.findByText(/There is no mailbox for you/)).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).queryByRole("link", { name: "Voicemail" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "My mailbox" })).not.toBeInTheDocument();
  });

  it.each(["AGENT", "SUPERVISOR"])("is offered to a %s who owns an extension", async (role) => {
    server.use(...voicemailHandlersAs("owner"));
    renderApp(routes, "/", as(role));
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(await within(nav).findByRole("link", { name: "Voicemail" })).toHaveAttribute("href", "/voicemail");
  });

  it("is offered to an administrator whatever they own", async () => {
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [] })));
    renderApp(routes, "/");
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Voicemail" })).toHaveAttribute("href", "/voicemail");
  });

  it("asks nothing of the server for a role without voicemail", async () => {
    let asked = false;
    server.use(pbxHandler(m.listMailboxes, () => { asked = true; return { mailboxes: [] }; }));
    renderApp(routes, "/voicemail", as("AUDITOR"));
    expect(await screen.findByText(/There is no mailbox for you/)).toBeInTheDocument();
    expect(asked).toBe(false);
  });
});

describe("Voicemail messages (task 4.5)", () => {
  it("lists New and Saved with caller, time and length", async () => {
    server.use(...voicemailHandlersAs("owner"));
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    const newTab = await screen.findByRole("tab", { name: /New \(2\)/ });
    expect(newTab).toHaveAttribute("aria-selected", "true");
    const newTable = await screen.findByRole("table", { name: "New voicemail messages" });
    expect(within(newTable).getByText("Marie Tchoumi (+237670000011)")).toBeInTheDocument();
    expect(within(newTable).getByText("0:14")).toBeInTheDocument();

    const savedTab = screen.getByRole("tab", { name: /Saved \(1\)/ });
    await user.click(savedTab);
    expect(savedTab).toHaveAttribute("aria-selected", "true");
    const savedTable = await screen.findByRole("table", { name: "Saved voicemail messages" });
    expect(within(savedTable).getByText("Paul Fokou (+237670000012)")).toBeInTheDocument();
    expect(within(savedTable).getByText("0:29")).toBeInTheDocument();

    // Helper edge cases
    expect(formatDuration(0)).toBe("0:00");
    expect(formatCaller({ callerName: "", callerNumber: "+237600" })).toBe("+237600");
    expect(formatCaller({ callerName: "", callerNumber: "" })).toBe("Unknown caller");
  });

  it("plays through an audio element and re-mints an expired URL", async () => {
    let calls = 0;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        calls++;
        if (calls === 1) {
          return {
            url: "/media/rec/tok-expired-first",
            // Already expired so an audio error triggers automatic re-mint.
            expiresAt: tsOffset(-10_000),
          };
        }
        return {
          url: "/media/rec/tok-fresh-second",
          expiresAt: tsOffset(5 * 60_000),
        };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    const playBtn = await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ });
    await user.click(playBtn);

    const player = await screen.findByRole("region", { name: "Voicemail player" });
    const firstAudio = within(player).getByLabelText(/Audio from Marie Tchoumi/);
    expect(firstAudio.tagName).toBe("AUDIO");
    expect(firstAudio).toHaveAttribute("src", "/media/rec/tok-expired-first");
    expect(calls).toBe(1);

    // Expired URL errors -> console re-mints a fresh URL automatically.
    fireEvent.error(firstAudio);
    await waitFor(() => {
      const nextAudio = within(player).getByLabelText(/Audio from Marie Tchoumi/);
      expect(nextAudio).toHaveAttribute("src", "/media/rec/tok-fresh-second");
    });
    expect(calls).toBe(2);
  });

  it("shows 'This message's audio could not be read' when playback fails", async () => {
    server.use(...voicemailHandlersAs("owner"));
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    await user.click(await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ }));
    const player = await screen.findByRole("region", { name: "Voicemail player" });
    const audio = within(player).getByLabelText(/Audio from Marie Tchoumi/);
    // Non-expired URL failing (e.g. corrupt object) shows the LLD copy.
    fireEvent.error(audio);
    expect(await within(player).findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);
  });

  it("deletes only after the confirm dialog", async () => {
    const deleted: string[][] = [];
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.deleteVoicemail, (req) => {
        deleted.push([...req.messageIds]);
        return {};
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    await user.click(await screen.findByRole("button", { name: /Delete message from Marie Tchoumi/ }));
    const dialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    // Cancelling sends nothing.
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(deleted).toEqual([]);

    // Confirming deletes the message.
    await user.click(screen.getByRole("button", { name: /Delete message from Marie Tchoumi/ }));
    const confirmDialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(confirmDialog).getByRole("button", { name: "Delete message" }));
    await waitFor(() => expect(deleted).toEqual([[voicemailMessageIds.anaNew]]));
    expect(await screen.findByText("Message deleted.")).toBeInTheDocument();
  });

  it("shows 'This link has expired; open Voicemail'", async () => {
    server.use(...voicemailHandlersAs("owner"));
    renderApp(routes, `/voicemail/${voicemailMessageIds.anaExpiredLink}`, as("AGENT"));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(EXPIRED_LINK_TEXT);
    expect(within(alert).getByRole("link", { name: "Open Voicemail" })).toHaveAttribute("href", "/voicemail");
  });

  it("opens a valid /voicemail/:id deep link with playback, save, and delete", async () => {
    const marked: { ids: string[]; folder: VoicemailFolder }[] = [];
    const deleted: string[][] = [];
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.markVoicemail, (req) => {
        marked.push({ ids: [...req.messageIds], folder: req.folder });
        return {};
      }),
      pbxHandler(m.deleteVoicemail, (req) => {
        deleted.push([...req.messageIds]);
        return {};
      }),
    );
    const user = userEvent.setup();
    const { router } = renderApp(routes, `/voicemail/${voicemailMessageIds.anaNew}`, as("AGENT"));

    expect(await screen.findByText("Marie Tchoumi (+237670000011)")).toBeInTheDocument();
    expect(screen.getByText("0:14")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Play" }));
    const audio = await screen.findByLabelText(/Audio from Marie Tchoumi/);
    expect(audio).toHaveAttribute("src", `/media/rec/tok-${voicemailMessageIds.anaNew}`);

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(marked).toEqual([{ ids: [voicemailMessageIds.anaNew], folder: VoicemailFolder.SAVED }]));

    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete message" }));
    await waitFor(() => expect(deleted).toEqual([[voicemailMessageIds.anaNew]]));
    await waitFor(() => expect(router.state.location.pathname).toBe("/voicemail"));
  });

  it("reports a missing or failed /voicemail/:id message cleanly", async () => {
    server.use(...voicemailHandlersAs("owner"));
    renderApp(routes, "/voicemail/00000000-0000-4000-8000-00000000ffff", as("AGENT"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Message could not be loaded");
  });

  it("asks for a reason before Listen", async () => {
    let minted = false;
    server.use(...voicemailHandlersAs("admin"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        minted = true;
        return { url: "/media/rec/tok-ben", expiresAt: tsOffset(60_000) };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("TENANT_ADMIN"));

    const adminTable = await screen.findByRole("table", { name: "Mailboxes of this tenant" });
    await user.click(within(adminTable).getByRole("button", { name: "Messages for 1002" }));

    const listenBtn = await screen.findByRole("button", { name: /Listen to message from Denis Kamga/ });
    await user.click(listenBtn);

    const dialog = await screen.findByRole("dialog", { name: "Listen to voicemail" });
    await user.click(within(dialog).getByRole("button", { name: "Listen" }));
    expect(within(dialog).getByLabelText(/Reason/)).toHaveAccessibleDescription(new RegExp(t.listenReasonRequired));
    expect(minted).toBe(false);
    expect(dialog).toBeInTheDocument();
  });

  it("sends the reason with Listen and plays", async () => {
    let sentReason: string | undefined;
    server.use(...voicemailHandlersAs("admin"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, (req) => {
        sentReason = req.reason;
        return {
          url: `/media/rec/tok-${req.messageId}`,
          expiresAt: tsOffset(5 * 60_000),
        };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("TENANT_ADMIN"));

    const adminTable = await screen.findByRole("table", { name: "Mailboxes of this tenant" });
    await user.click(within(adminTable).getByRole("button", { name: "Messages for 1002" }));
    await user.click(await screen.findByRole("button", { name: /Listen to message from Denis Kamga/ }));

    const dialog = await screen.findByRole("dialog", { name: "Listen to voicemail" });
    await user.type(within(dialog).getByLabelText(/Reason/), "Support ticket #42");
    await user.click(within(dialog).getByRole("button", { name: "Listen" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sentReason).toBe("Support ticket #42");
    const audio = await screen.findByLabelText(/Audio from Denis Kamga/);
    expect(audio).toHaveAttribute("src", `/media/rec/tok-${voicemailMessageIds.benNew}`);

    // Close the administrator messages panel cleanly.
    await user.click(screen.getByRole("button", { name: "Close messages" }));
    expect(screen.queryByLabelText(/Audio from Denis Kamga/)).not.toBeInTheDocument();
  });

  it("keeps a server refusal inside the Listen dialog and handles Save/Mark errors", async () => {
    server.use(...voicemailHandlersAs("admin"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => new ConnectRefusal("invalid_argument", t.listenReasonRequired)),
      pbxHandler(m.markVoicemail, () => new ConnectRefusal("not_found", t.messageNotFound)),
      pbxHandler(m.listVoicemails, () => ({ messages: [voicemailMessageFixtures.benNew] })),
      pbxHandler(m.listMailboxes, (req) => ({ mailboxes: req.ownedOnly ? [] : [mailboxFixtures.ben] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("TENANT_ADMIN"));

    const adminTable = await screen.findByRole("table", { name: "Mailboxes of this tenant" });
    await user.click(within(adminTable).getByRole("button", { name: "Messages for 1002" }));

    await user.click(await screen.findByRole("button", { name: /Listen to message from Denis Kamga/ }));
    const dialog = await screen.findByRole("dialog", { name: "Listen to voicemail" });
    await user.type(within(dialog).getByLabelText(/Reason/), "Audit");
    await user.click(within(dialog).getByRole("button", { name: "Listen" }));
    expect(await within(dialog).findByLabelText(/Reason/)).toHaveAccessibleDescription(new RegExp(t.listenReasonRequired));
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    await user.click(screen.getByRole("button", { name: /Save message from Denis Kamga/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent(t.messageNotFound);
  });

  it("handles Mark new, switching back to New, and owner playback/delete/list errors", async () => {
    const marked: VoicemailFolder[] = [];
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.markVoicemail, (req) => {
        marked.push(req.folder);
        return {};
      }),
      pbxHandler(m.getVoicemailPlaybackURL, () => new ConnectRefusal("not_found", t.messageNotFound)),
      pbxHandler(m.deleteVoicemail, () => new ConnectRefusal("not_found", t.messageNotFound)),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    // Owner Play error shows alert.
    await user.click(await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent(t.messageNotFound);

    // Delete failure shows alert and closes confirm dialog.
    await user.click(screen.getByRole("button", { name: /Delete message from Marie Tchoumi/ }));
    const delDialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(delDialog).getByRole("button", { name: "Delete message" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(t.messageNotFound);

    // Switch to Saved, click Mark new, then switch back to New.
    await user.click(screen.getByRole("tab", { name: /Saved \(1\)/ }));
    await user.click(await screen.findByRole("button", { name: /Mark new message from Paul Fokou/ }));
    await waitFor(() => expect(marked).toEqual([VoicemailFolder.NEW]));
    await user.click(screen.getByRole("tab", { name: /New \(2\)/ }));
    expect(await screen.findByRole("table", { name: "New voicemail messages" })).toBeInTheDocument();
  });

  it("reports when messages cannot be listed", async () => {
    server.use(...voicemailHandlersAs("owner"));
    server.use(pbxHandler(m.listVoicemails, () => new ConnectRefusal("failed_precondition", "db down")));
    renderApp(routes, "/voicemail", as("AGENT"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Messages could not be loaded");
  });

  it("handles admin Listen with re-mint and corrupt error on /voicemail/:id, plus action errors", async () => {
    let urlCalls = 0;
    server.use(...voicemailHandlersAs("admin"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        urlCalls++;
        if (urlCalls === 1) {
          return { url: "/media/rec/tok-ben-expired", expiresAt: tsOffset(-5_000) };
        }
        return { url: "/media/rec/tok-ben-fresh", expiresAt: tsOffset(5 * 60_000) };
      }),
      pbxHandler(m.markVoicemail, () => new ConnectRefusal("not_found", t.messageNotFound)),
      pbxHandler(m.deleteVoicemail, () => new ConnectRefusal("not_found", t.messageNotFound)),
    );
    const user = userEvent.setup();
    renderApp(routes, `/voicemail/${voicemailMessageIds.benNew}`, as("TENANT_ADMIN"));

    expect(await screen.findByText("Denis Kamga (+237670000020)", { exact: true })).toBeInTheDocument();
    // Open Listen dialog, press Escape to close, then re-open and submit reason.
    await user.click(screen.getByRole("button", { name: "Listen" }));
    expect(await screen.findByRole("dialog", { name: "Listen to voicemail" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: "Listen" }));
    const dialog = await screen.findByRole("dialog", { name: "Listen to voicemail" });
    await user.type(within(dialog).getByLabelText(/Reason/), "Audit review");
    await user.click(within(dialog).getByRole("button", { name: "Listen" }));

    const firstAudio = await screen.findByLabelText(/Audio from Denis Kamga/);
    expect(firstAudio).toHaveAttribute("src", "/media/rec/tok-ben-expired");
    // Expired audio triggers re-mint; second error shows corrupt-audio copy.
    fireEvent.error(firstAudio);
    await waitFor(() => expect(screen.getByLabelText(/Audio from Denis Kamga/)).toHaveAttribute("src", "/media/rec/tok-ben-fresh"));
    fireEvent.error(screen.getByLabelText(/Audio from Denis Kamga/));
    expect(await screen.findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);

    // Save error & Delete cancel + error.
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(t.messageNotFound)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Delete" }));
    const delDialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(delDialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Delete" }));
    const delDialog2 = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(delDialog2).getByRole("button", { name: "Delete message" }));
    expect(await screen.findByText(t.messageNotFound)).toBeInTheDocument();
  });
});
