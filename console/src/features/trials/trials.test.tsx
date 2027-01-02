import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import type { RouteObject } from "react-router";
import { describe, expect, it } from "vitest";
import { SignUpRefusalReason, SignUpRefusalSchema } from "../../api/gen/atsapbx/v1/auth_pb";
import { trialHandlersAs, trialNow } from "../../api/mocks/trial";
import { errorDetail } from "../../api/testing";
import { routes } from "../../app/routes";
import { COMPLETE_GOOGLE_SIGN_IN_URL, server } from "../../test/msw";
import { renderApp, signedIn, tenantA, TEST_BASE } from "../../test/session";
import { initialSession } from "../auth/session";
import { TrialsPage } from "./TrialsPage";
import { endText, extensionsText, purgeDueText, refusalText } from "./copy";
import type { TrialRow } from "./adapter";

// self-signup-google task 3.5 (C tier): the Trials screen for platform
// administrators against the 3.0c MSW mocks, and the "Your trial has
// ended" page reached from each way in.

const platformAdmin = signedIn({ memberships: [{ ...tenantA, roles: ["PLATFORM_ADMIN"] }] });
const signedOut = { ...initialSession, status: "signed-out" as const };

function renderTrials() {
  // The page is rendered inside the real shell; the pinned clock keeps
  // "days left" stable against the mocks' fixed trial dates.
  const pin = (list: RouteObject[]): RouteObject[] =>
    list.map((r) =>
      r.path === "trials" ? { ...r, element: <TrialsPage now={trialNow} /> } : r.children ? { ...r, children: pin(r.children) } : r,
    );
  const pinned = pin(routes);
  return renderApp(pinned, "/trials", platformAdmin);
}

async function rowOf(company: string) {
  const cell = await screen.findByText(company);
  const row = cell.closest("tr");
  if (!row) throw new Error(`no row for ${company}`);
  return row;
}

async function choose(company: string, action: string) {
  const user = userEvent.setup();
  await user.click(within(await rowOf(company)).getByRole("button", { name: `Actions for ${company}` }));
  await user.click(screen.getByRole("menuitem", { name: action }));
  return user;
}

describe("Trials screen", () => {
  it("is for platform administrators only, and never lists trials for anyone else", async () => {
    let asked = false;
    server.use(http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/ListTrials`, () => {
      asked = true;
      return HttpResponse.json({});
    }));
    renderApp(routes, "/trials", signedIn());
    expect(await screen.findByText("Only a platform administrator can manage trials.")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Trials" })).not.toBeInTheDocument();
    expect(asked).toBe(false);
  });

  it("lists every trial with state, days left, extensions used of the limit, outbound approval and the purge-due count", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    renderTrials();
    expect(await screen.findByRole("link", { name: "Trials" })).toBeInTheDocument();
    const acme = await rowOf("Acme Dental");
    expect(within(acme).getByText("owner@acme.example")).toBeInTheDocument();
    expect(within(acme).getByText("Active")).toBeInTheDocument();
    expect(within(acme).getByText("10 days left")).toBeInTheDocument();
    expect(within(acme).getByText("3 of 5")).toBeInTheDocument();
    expect(within(acme).getByText("Needs approval")).toBeInTheDocument();

    const bakery = await rowOf("Bakery Ndole");
    expect(within(bakery).getByText("Ended")).toBeInTheDocument();
    expect(within(bakery).getByText("Ended 6 days ago")).toBeInTheDocument();
    expect(within(bakery).getByText("Approved")).toBeInTheDocument();

    expect(within(await rowOf("Old Garage")).getByText("Purge due")).toBeInTheDocument();
    const clinic = await rowOf("Clinic Bonapriso");
    expect(within(clinic).getByText("Converted")).toBeInTheDocument();
    expect(within(clinic).getByText("9, no trial limit")).toBeInTheDocument();
    expect(within(clinic).getByText("No end")).toBeInTheDocument();
    expect(within(clinic).queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();

    expect(screen.getByText(purgeDueText(1))).toBeInTheDocument();
  });

  it("filters by state and keeps the purge-due count", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    const user = userEvent.setup();
    renderTrials();
    await rowOf("Acme Dental");
    await user.selectOptions(screen.getByLabelText("State"), "Ended");
    await waitFor(() => expect(screen.queryByText("Acme Dental")).not.toBeInTheDocument());
    expect(screen.getByText("Bakery Ndole")).toBeInTheDocument();
    expect(screen.getByText(purgeDueText(1))).toBeInTheDocument();
  });

  it("says what appears when there are no trials", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true, trials: [] }));
    renderTrials();
    expect(await screen.findByText("No trials yet")).toBeInTheDocument();
  });

  it("offers only the actions the trial's state allows", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    const user = userEvent.setup();
    renderTrials();
    await user.click(within(await rowOf("Old Garage")).getByRole("button", { name: "Actions for Old Garage" }));
    const items = screen.getAllByRole("menuitem").map((i) => i.textContent);
    expect(items).toEqual(["Extend trial", "Convert to full account"]);
  });

  it("approves outbound calls after a confirmation naming the company", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    renderTrials();
    const user = await choose("Acme Dental", "Approve outbound calls");
    const dialog = await screen.findByRole("dialog", { name: "Approve outbound calls for Acme Dental?" });
    await user.click(within(dialog).getByRole("button", { name: "Approve outbound calls" }));
    expect(await screen.findByText("Outbound calls approved for Acme Dental.")).toBeInTheDocument();
    await waitFor(async () => expect(within(await rowOf("Acme Dental")).getByText("Approved")).toBeInTheDocument());
  });

  it("extends an ended trial by the days chosen, refusing days outside 1 to 30 before sending", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    renderTrials();
    const user = await choose("Bakery Ndole", "Extend trial");
    const dialog = await screen.findByRole("dialog", { name: "Extend the trial of Bakery Ndole?" });
    const days = within(dialog).getByLabelText(/Days to add/);
    await user.clear(days);
    await user.type(days, "31");
    await user.click(within(dialog).getByRole("button", { name: "Extend trial" }));
    expect(await within(dialog).findByText("Enter a whole number of days from 1 to 30.")).toBeInTheDocument();
    await user.clear(days);
    await user.type(days, "7");
    await user.click(within(dialog).getByRole("button", { name: "Extend trial" }));
    expect(await screen.findByText(/^Trial of Bakery Ndole now ends/)).toBeInTheDocument();
    await waitFor(async () => expect(within(await rowOf("Bakery Ndole")).getByText("7 days left")).toBeInTheDocument());
  });

  it("ends a trial after a destructive confirmation that starts on Cancel", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    renderTrials();
    const user = await choose("Acme Dental", "End trial now");
    const dialog = await screen.findByRole("dialog", { name: "End the trial of Acme Dental now?" });
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
    expect(dialog).toHaveTextContent("Calls in progress continue");
    await user.click(within(dialog).getByRole("button", { name: "End trial" }));
    expect(await screen.findByText("Trial of Acme Dental ended.")).toBeInTheDocument();
  });

  it("converts a trial", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    renderTrials();
    const user = await choose("Bakery Ndole", "Convert to full account");
    const dialog = await screen.findByRole("dialog", { name: "Convert Bakery Ndole to a full account?" });
    await user.click(within(dialog).getByRole("button", { name: "Convert to full account" }));
    expect(await screen.findByText("Bakery Ndole is now a full account.")).toBeInTheDocument();
  });

  it("shows the console's text for a stale trial and reloads the list", async () => {
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/EndTrial`, () =>
        HttpResponse.json({ code: "aborted", message: "Someone else changed this trial; reload" }, { status: 409 })),
      ...trialHandlersAs({ platformAdmin: true }),
    );
    renderTrials();
    const user = await choose("Acme Dental", "End trial now");
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "End trial" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Someone else changed this trial. The list has been reloaded");
  });

  it("shows a refusal in the console's words, never the raw message", async () => {
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/ApproveTrialOutbound`, () =>
        HttpResponse.json({ code: "failed_precondition", message: "Extend this trial before approving outbound calls" }, { status: 400 })),
      ...trialHandlersAs({ platformAdmin: true }),
    );
    renderTrials();
    const user = await choose("Acme Dental", "Approve outbound calls");
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Approve outbound calls" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("it is due for purge");
  });
});

describe("Trials copy", () => {
  const base: TrialRow = {
    tenantId: "t", company: "Acme", adminEmail: "a@b.c", state: "active", endsAt: new Date(trialNow.getTime() + 86_400_000),
    expiredAt: null, maxExtensions: 5, extensionsUsed: 1, outboundApproved: false, etag: "1",
  };
  it("counts days and limits in plain words", () => {
    expect(endText(base, trialNow)).toBe("1 day left");
    expect(endText({ ...base, endsAt: trialNow }, trialNow)).toBe("Ends today");
    expect(endText({ ...base, state: "expired", endsAt: trialNow, expiredAt: trialNow }, trialNow)).toBe("Ended today");
    expect(endText({ ...base, state: "expired", expiredAt: new Date(trialNow.getTime() - 86_400_000) }, trialNow)).toBe("Ended 1 day ago");
    expect(extensionsText(base)).toBe("1 of 5");
    expect(purgeDueText(2)).toMatch(/^2 trials are due for purge/);
    expect(refusalText("Extend by 1 to 30 days")).toBe("Extend by 1 to 30 days.");
    expect(refusalText("anything else")).toBeNull();
  });
});

describe("Your trial has ended", () => {
  function trialEnded() {
    const d = errorDetail(SignUpRefusalSchema, { reason: SignUpRefusalReason.TRIAL_ENDED, operatorContact: "sales@operator.example" });
    return HttpResponse.json({ code: "failed_precondition", message: "Your trial has ended", details: [d] }, { status: 400 });
  }

  it("opens after a Google sign-in to an ended trial, with the contact", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => trialEnded()));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    expect(await screen.findByRole("heading", { name: "Your trial has ended" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "sales@operator.example" })).toHaveAttribute("href", "mailto:sales@operator.example");
  });

  it("opens after a password sign-in to an ended trial", async () => {
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.AuthService/DiscoverSignIn`, () => HttpResponse.json({ method: "SIGN_IN_METHOD_PASSWORD" })),
      http.post(`${TEST_BASE}/atsapbx.v1.AuthService/SignIn`, () => trialEnded()),
    );
    const user = userEvent.setup();
    renderApp(routes, "/sign-in", signedOut);
    await user.type(await screen.findByLabelText("Email"), "owner@acme.example");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.type(await screen.findByLabelText("Password"), "correct horse battery");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("heading", { name: "Your trial has ended" })).toBeInTheDocument();
    expect(screen.getByText("sales@operator.example")).toBeInTheDocument();

    // Back to sign in shows the form again, not the page once more.
    await user.click(screen.getByRole("link", { name: "Back to sign in" }));
    expect(await screen.findByLabelText("Email")).toBeInTheDocument();
  });

  it("opens when restoring the session of an ended trial", async () => {
    server.use(http.post(`${TEST_BASE}/atsapbx.v1.AuthService/RefreshSession`, () => trialEnded()));
    const { controller } = renderApp(routes, "/", initialSession);
    await controller.restore();
    expect(await screen.findByRole("heading", { name: "Your trial has ended" })).toBeInTheDocument();
  });

  it("names no contact it was not given", async () => {
    renderApp(routes, "/trial-ended", signedOut);
    expect(await screen.findByText(/contact the company that provides this service/)).toBeInTheDocument();
  });
});
