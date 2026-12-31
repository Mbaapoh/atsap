import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http } from "msw";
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
import {
  CORRUPT_AUDIO_TEXT,
  EXPIRED_LINK_TEXT,
  formatCaller,
  formatDuration,
  mailboxLabel,
  MAX_PLAYBACK_REMINTS,
  parseVoicemailRef,
  shouldRemintPlayback,
  voicemailRef,
} from "./adapter";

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
    expect(screen.getByRole("tabpanel")).toHaveAttribute("aria-labelledby", savedTab.id);
    const savedTable = await screen.findByRole("table", { name: "Saved voicemail messages" });
    expect(within(savedTable).getByText("Paul Fokou (+237670000012)")).toBeInTheDocument();
    expect(within(savedTable).getByText("0:29")).toBeInTheDocument();

    // WAI-ARIA roving keyboard navigation between New and Saved tabs.
    savedTab.focus();
    await user.keyboard("{ArrowLeft}");
    expect(newTab).toHaveFocus();
    expect(newTab).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{ArrowRight}");
    expect(savedTab).toHaveFocus();
    expect(savedTab).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{Home}");
    expect(newTab).toHaveFocus();
    await user.keyboard("{End}");
    expect(savedTab).toHaveFocus();
    await user.keyboard("x");
    expect(savedTab).toHaveAttribute("aria-selected", "true");

    // Helper edge cases
    expect(formatDuration(0)).toBe("0:00");
    expect(formatCaller({ callerName: "", callerNumber: "+237600" })).toBe("+237600");
    expect(formatCaller({ callerName: "", callerNumber: "" })).toBe("Unknown caller");
    expect(voicemailRef("mb-1")).toBe('{"mailbox_id":"mb-1"}');
    expect(parseVoicemailRef('{"mailbox_id":"mb-1"}')).toBe("mb-1");
    expect(parseVoicemailRef("not-json")).toBe("");
    expect(parseVoicemailRef("{}")).toBe("");
    expect(mailboxLabel({ number: "1001", name: "Ana Ndip" })).toBe("1001 · Ana Ndip");
    expect(mailboxLabel({ number: "1001", name: "" })).toBe("1001");
  });

  it("plays through an audio element and re-mints an expired URL up to the cap", async () => {
    let calls = 0;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        calls++;
        return {
          url: `/media/rec/tok-attempt-${String(calls)}`,
          expiresAt: tsOffset(-5_000),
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
    expect(firstAudio).toHaveAttribute("src", "/media/rec/tok-attempt-1");
    expect(calls).toBe(1);

    // Pre-load error allows one unconditional re-mint (covers clock skew).
    fireEvent.error(firstAudio);
    await waitFor(() => {
      expect(within(player).getByLabelText(/Audio from Marie Tchoumi/)).toHaveAttribute("src", "/media/rec/tok-attempt-2");
    });
    expect(calls).toBe(2);

    // Post-load error on an expired grant re-mints once more (up to MAX_PLAYBACK_REMINTS = 2).
    fireEvent.canPlay(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    fireEvent.error(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    await waitFor(() => {
      expect(within(player).getByLabelText(/Audio from Marie Tchoumi/)).toHaveAttribute("src", "/media/rec/tok-attempt-3");
    });
    expect(calls).toBe(1 + MAX_PLAYBACK_REMINTS);

    // A further error after hitting the cap shows corrupt-audio copy instead of looping.
    fireEvent.loadedData(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    fireEvent.error(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    expect(await within(player).findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);
    expect(calls).toBe(1 + MAX_PLAYBACK_REMINTS);

    // Direct helper edge checks.
    const now = 1_000_000;
    expect(shouldRemintPlayback({ url: "/media/rec/x", expiresAt: new Date(now + 60_000) }, true, 0, now)).toBe(false);
    expect(shouldRemintPlayback({ url: "/media/rec/x", expiresAt: new Date(now + 10_000) }, true, 0, now)).toBe(true);
    expect(shouldRemintPlayback({ url: "/media/rec/x", expiresAt: null }, true, 0, now)).toBe(false);
    expect(shouldRemintPlayback({ url: "/media/rec/x", expiresAt: new Date(now - 10_000) }, false, 1, now)).toBe(false);
    expect(shouldRemintPlayback({ url: "/media/rec/x", expiresAt: new Date(now - 10_000) }, true, MAX_PLAYBACK_REMINTS, now)).toBe(false);
  });

  it("shows corrupt-audio copy immediately without re-minting when a loaded non-expired stream fails", async () => {
    let calls = 0;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        calls++;
        return {
          url: `/media/rec/tok-corrupt-mid-${String(calls)}`,
          expiresAt: tsOffset(5 * 60_000),
        };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    await user.click(await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ }));
    const player = await screen.findByRole("region", { name: "Voicemail player" });
    const audio = within(player).getByLabelText(/Audio from Marie Tchoumi/);
    expect(calls).toBe(1);

    fireEvent.canPlay(audio);
    fireEvent.error(audio);
    expect(await within(player).findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);
    expect(calls).toBe(1);
  });

  it("shows 'This message's audio could not be read' when playback fails", async () => {
    let calls = 0;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        calls++;
        return { url: `/media/rec/tok-corrupt-${String(calls)}`, expiresAt: tsOffset(5 * 60_000) };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/voicemail", as("AGENT"));

    await user.click(await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ }));
    const player = await screen.findByRole("region", { name: "Voicemail player" });
    // First error tries one re-mint; a second error without canPlay shows the LLD copy.
    fireEvent.error(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    await waitFor(() => expect(within(player).getByLabelText(/Audio from Marie Tchoumi/)).toHaveAttribute("src", "/media/rec/tok-corrupt-2"));
    fireEvent.error(within(player).getByLabelText(/Audio from Marie Tchoumi/));
    expect(await within(player).findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);

    // If re-mint itself fails, the alert appears immediately.
    let failNext = false;
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        if (failNext) return new ConnectRefusal("not_found", t.messageNotFound);
        failNext = true;
        return { url: "/media/rec/tok-will-fail-remint", expiresAt: tsOffset(5 * 60_000) };
      }),
    );
    await user.click(screen.getByRole("button", { name: /Play message from Marie Tchoumi/ }));
    const audio = await within(player).findByLabelText(/Audio from Marie Tchoumi/);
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

    // Start playing first so confirming delete also clears the active player.
    await user.click(await screen.findByRole("button", { name: /Play message from Marie Tchoumi/ }));
    expect(await screen.findByRole("region", { name: "Voicemail player" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Delete message from Marie Tchoumi/ }));
    const dialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    // Cancelling sends nothing.
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(deleted).toEqual([]);

    // Confirming deletes the message, clears playback, and moves focus to the panel heading.
    await user.click(screen.getByRole("button", { name: /Delete message from Marie Tchoumi/ }));
    const confirmDialog = await screen.findByRole("dialog", { name: "Delete voicemail message?" });
    await user.click(within(confirmDialog).getByRole("button", { name: "Delete message" }));
    await waitFor(() => expect(deleted).toEqual([[voicemailMessageIds.anaNew]]));
    expect(await screen.findByText("Message deleted.")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Voicemail player" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 3, name: /Messages · 1001/ })).toHaveFocus();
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

  it("waits for ownership to settle on /voicemail/:id so the owner never sees Listen", async () => {
    let releaseOwned: (() => void) | undefined;
    const gate = new Promise<void>((resolve) => { releaseOwned = resolve; });
    let sentReason: string | undefined = "sentinel";
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      http.post("http://localhost:3000/atsapbx.v1.PbxService/ListMailboxes", async () => {
        await gate;
      }),
      pbxHandler(m.getVoicemailPlaybackURL, (req) => {
        sentReason = req.reason;
        return { url: `/media/rec/tok-${req.messageId}`, expiresAt: tsOffset(5 * 60_000) };
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, `/voicemail/${voicemailMessageIds.anaNew}`, as("AGENT"));

    // Message details appear, but neither Listen nor Play is shown until owned mailboxes settle.
    expect(await screen.findByText("Marie Tchoumi (+237670000011)", { exact: true })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Listen" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Play" })).not.toBeInTheDocument();

    releaseOwned?.();
    const playBtn = await screen.findByRole("button", { name: "Play" });
    expect(screen.queryByRole("button", { name: "Listen" })).not.toBeInTheDocument();
    await user.click(playBtn);
    await waitFor(() => expect(sentReason).toBeUndefined());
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

    // Non-field server refusal renders as an Alert inside the open dialog.
    server.use(pbxHandler(m.getVoicemailPlaybackURL, () => new ConnectRefusal("not_found", t.messageNotFound)));
    await user.click(within(dialog).getByRole("button", { name: "Listen" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(t.messageNotFound);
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
        return { url: "/media/rec/tok-ben-fresh", expiresAt: tsOffset(-5_000) };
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
    // Pre-load error triggers 1st re-mint; post-load error on an expired grant
    // triggers 2nd (final) re-mint; a 3rd error shows corrupt-audio copy.
    fireEvent.error(firstAudio);
    await waitFor(() => expect(screen.getByLabelText(/Audio from Denis Kamga/)).toHaveAttribute("src", "/media/rec/tok-ben-fresh"));
    fireEvent.canPlay(screen.getByLabelText(/Audio from Denis Kamga/));
    fireEvent.error(screen.getByLabelText(/Audio from Denis Kamga/));
    await waitFor(() => expect(urlCalls).toBe(3));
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

  it("handles owner play refusal and re-mint failure on /voicemail/:id", async () => {
    let calls = 0;
    server.use(...voicemailHandlersAs("owner"));
    server.use(
      pbxHandler(m.getVoicemailPlaybackURL, () => {
        calls++;
        if (calls === 1) return new ConnectRefusal("not_found", t.messageNotFound);
        if (calls === 2) return { url: "/media/rec/tok-owner-1", expiresAt: tsOffset(5 * 60_000) };
        return new ConnectRefusal("not_found", t.messageNotFound);
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, `/voicemail/${voicemailMessageIds.anaNew}`, as("AGENT"));

    // First Play attempt fails -> actionError alert shown.
    await user.click(await screen.findByRole("button", { name: "Play" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(t.messageNotFound);

    // Second Play succeeds, then audio error + failed re-mint -> corrupt-audio alert shown.
    await user.click(screen.getByRole("button", { name: "Play" }));
    const audio = await screen.findByLabelText(/Audio from Marie Tchoumi/);
    fireEvent.error(audio);
    expect(await screen.findByRole("alert")).toHaveTextContent(CORRUPT_AUDIO_TEXT);
  });
});
