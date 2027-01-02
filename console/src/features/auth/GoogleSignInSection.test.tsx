import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { googleLinkHandlersAs, mockCurrentPassword, mockLinkedAt } from "../../api/mocks/googleLink";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn } from "../../test/session";
import { GOOGLE_COPY } from "./GoogleSignInSection";

const GET_GOOGLE_LINK_URL = "http://localhost:3000/atsapbx.v1.AuthService/GetGoogleLink";
const UNLINK_GOOGLE_URL = "http://localhost:3000/atsapbx.v1.AuthService/UnlinkGoogle";
const since = new Intl.DateTimeFormat(undefined, { dateStyle: "long" }).format(mockLinkedAt);

const section = async () => {
  const heading = await screen.findByRole("heading", { level: 2, name: "Google sign-in" });
  return heading.closest("section") as HTMLElement;
};

describe("Account: Google sign-in", () => {
  it("offers to link when no Google account is linked", async () => {
    renderApp(routes, "/account", signedIn());
    const s = await section();
    expect(await within(s).findByRole("button", { name: "Link Google account" })).toBeInTheDocument();
    expect(within(s).queryByText(/Linked to/)).not.toBeInTheDocument();
    expect(within(s).queryByRole("button", { name: "Unlink Google account" })).not.toBeInTheDocument();
  });

  it("shows the linked account and its date instead of the link form", async () => {
    server.use(...googleLinkHandlersAs({ linked: true, email: "ana.personal@gmail.com" }));
    renderApp(routes, "/account", signedIn());
    const s = await section();
    const linked = await within(s).findByText(/Linked to/);
    expect(linked).toHaveTextContent(`Linked to ana.personal@gmail.com since ${since}.`);
    expect(within(s).getByRole("button", { name: "Unlink Google account" })).toBeInTheDocument();
    expect(within(s).queryByRole("button", { name: "Link Google account" })).not.toBeInTheDocument();
  });

  it("unlinks with the current password, then offers Link again", async () => {
    server.use(...googleLinkHandlersAs({ linked: true }));
    const user = userEvent.setup();
    renderApp(routes, "/account?google=linked", signedIn());
    const s = await section();
    expect(await within(s).findByText("Google account linked")).toBeInTheDocument();
    await user.type(await within(s).findByLabelText("Your password"), mockCurrentPassword);
    await user.click(within(s).getByRole("button", { name: "Unlink Google account" }));

    expect(await screen.findByText(GOOGLE_COPY.unlinked)).toBeInTheDocument();
    expect(await within(s).findByRole("button", { name: "Link Google account" })).toBeInTheDocument();
    expect(within(s).queryByText(/Linked to/)).not.toBeInTheDocument();
    expect(within(s).queryByText("Google account linked")).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Google sign-in" })).toHaveFocus();
  });

  it("asks for the password before calling the server", async () => {
    let called = false;
    server.use(http.post(UNLINK_GOOGLE_URL, () => {
      called = true;
      return HttpResponse.json({});
    }), ...googleLinkHandlersAs({ linked: true }));
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    const s = await section();
    await user.click(await within(s).findByRole("button", { name: "Unlink Google account" }));
    expect(within(s).getByLabelText("Your password")).toHaveAccessibleDescription("Enter your password.");
    expect(within(s).getByLabelText("Your password")).toHaveFocus();
    expect(called).toBe(false);
  });

  it("keeps the link and says so on a wrong password", async () => {
    server.use(...googleLinkHandlersAs({ linked: true }));
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    const s = await section();
    await user.type(await within(s).findByLabelText("Your password"), "not-my-password");
    await user.click(within(s).getByRole("button", { name: "Unlink Google account" }));
    await waitFor(() => expect(within(s).getByLabelText("Your password")).toHaveAccessibleDescription(GOOGLE_COPY.wrongPassword));
    expect(within(s).getByLabelText("Your password")).toHaveValue("");
    expect(within(s).getByText(/Linked to/)).toBeInTheDocument();
  });

  it("explains that Google cannot be unlinked without a password", async () => {
    server.use(...googleLinkHandlersAs({ linked: true, passwordSet: false }));
    renderApp(routes, "/account", signedIn());
    const s = await section();
    expect(await within(s).findByText(/Google is your only way to sign in/)).toBeInTheDocument();
    expect(within(s).queryByRole("button", { name: "Unlink Google account" })).not.toBeInTheDocument();
    expect(within(s).getByRole("link", { name: "Get an email to set a password" })).toHaveAttribute("href", "/forgot-password");
  });

  it("shows the server's no-password refusal in the console's words", async () => {
    // MSW prefers the first handler given, so the override goes first.
    server.use(
      http.post(UNLINK_GOOGLE_URL, () => HttpResponse.json({ code: "failed_precondition", message: "internal wording" }, { status: 400 })),
      ...googleLinkHandlersAs({ linked: true }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    const s = await section();
    await user.type(await within(s).findByLabelText("Your password"), mockCurrentPassword);
    await user.click(within(s).getByRole("button", { name: "Unlink Google account" }));
    const alert = await within(s).findByRole("alert");
    expect(alert).toHaveTextContent(GOOGLE_COPY.onlyWayIn);
    expect(alert).not.toHaveTextContent("internal wording");
  });

  it("holds the form back while throttled", async () => {
    server.use(
      http.post(UNLINK_GOOGLE_URL, () =>
        HttpResponse.json({ code: "resource_exhausted", message: "slow down" }, { status: 429, headers: { "Retry-After": "120" } })),
      ...googleLinkHandlersAs({ linked: true }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    const s = await section();
    await user.type(await within(s).findByLabelText("Your password"), "guess");
    await user.click(within(s).getByRole("button", { name: "Unlink Google account" }));
    expect(await within(s).findByRole("alert")).toHaveTextContent("Too many attempts. Try again in 2 minutes.");
    expect(within(s).getByRole("button", { name: "Unlink Google account" })).toBeDisabled();
  });

  it("reads the server's INVALID_ARGUMENT on linking as a wrong password", async () => {
    server.use(http.post("http://localhost:3000/atsapbx.v1.AuthService/BeginGoogleLink", () =>
      HttpResponse.json({ code: "invalid_argument", message: "current password is not correct" }, { status: 400 })));
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    const s = await section();
    await user.type(await within(s).findByLabelText("Your password"), "not-my-password");
    await user.click(within(s).getByRole("button", { name: "Link Google account" }));
    expect(await within(s).findByRole("alert")).toHaveTextContent(GOOGLE_COPY.wrongPassword);
  });

  it("reports a state that cannot be loaded", async () => {
    server.use(http.post(GET_GOOGLE_LINK_URL, () => HttpResponse.json({}, { status: 503 })));
    renderApp(routes, "/account", signedIn());
    const s = await section();
    expect(await within(s).findByRole("alert")).toHaveTextContent(GOOGLE_COPY.loadFailed);
  });

  it("does not ask while a must-change password holds the session", async () => {
    let asked = false;
    server.use(http.post(GET_GOOGLE_LINK_URL, () => {
      asked = true;
      return HttpResponse.json({});
    }));
    renderApp(routes, "/account", signedIn({ passwordChangeRequired: true }));
    const s = await section();
    expect(within(s).getByText(/Choose your own password first/)).toBeInTheDocument();
    expect(within(s).queryByRole("button", { name: "Link Google account" })).not.toBeInTheDocument();
    expect(asked).toBe(false);
  });
});
