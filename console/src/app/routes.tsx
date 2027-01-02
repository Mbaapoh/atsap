import { Outlet, type RouteObject } from "react-router";
import { AgentPage } from "../features/agent/AgentPage";
import { AccountPage } from "../features/auth/AccountPage";
import { ForgotPasswordPage } from "../features/auth/ForgotPasswordPage";
import { GoogleCallbackPage } from "../features/auth/GoogleCallbackPage";
import { RequireSession } from "../features/auth/RequireSession";
import { ResetPasswordPage } from "../features/auth/ResetPasswordPage";
import { SelectTenantPage } from "../features/auth/SelectTenantPage";
import { SessionExpiryNotice } from "../features/auth/SessionExpiryNotice";
import { SignInPage } from "../features/auth/SignInPage";
import { TrialEndedPage } from "../features/auth/TrialEndedPage";
import { TrialsPage } from "../features/trials/TrialsPage";
import { SignUpPage } from "../features/signup/SignUpPage";
import { SignUpSettingsPage } from "../features/signup/SignUpSettingsPage";
import { SignUpNotice, TrialBanner } from "../features/signup/TrialBanner";
import { TenantIndicator } from "../features/auth/TenantIndicator";
import { LicenceIndicator } from "../features/licence/LicenceIndicator";
import { LicencePage } from "../features/licence/LicencePage";
import { RequireLicence } from "../features/licence/RequireLicence";
import { OverviewPage } from "../features/overview/OverviewPage";
import { ReportsPage } from "../features/reports/ReportsPage";
import { FlowsPage } from "../features/flows/FlowsPage";
import { QueuesPage } from "../features/queues/QueuesPage";
import { SchedulesPage } from "../features/schedules/SchedulesPage";
import { UsersPage } from "../features/users/UsersPage";
import { VoicemailMessagePage } from "../features/voicemail/VoicemailMessagePage";
import { VoicemailPage } from "../features/voicemail/VoicemailPage";
import { ExtensionsPage } from "../features/extensions/ExtensionsPage";
import { CallsPage } from "../features/calls/CallsPage";
import { CallSessionBar } from "../features/calls/CallSessionBar";
import { NewCallAction } from "../features/calls/NewCall";
import { CallSessionProvider } from "../features/calls/session";
import { InCallIndicator } from "../features/softphone/InCallIndicator";
import { PhoneIndicator } from "../features/softphone/PhoneIndicator";
import { PhonePage } from "../features/softphone/PhonePage";
import { SoftphoneProvider } from "../features/softphone/SoftphoneProvider";
import { TrunksRoutesPage } from "../features/telephony/TrunksRoutesPage";
import { AppShell } from "./AppShell";
import { NotFound } from "./NotFound";

// The Phase A route tree (console brief §2, CONSOLE-DESIGN "Routes").
// Sign-in, recovery and Tenant choice sit outside the shell; everything
// else needs a session with a chosen Tenant. /reset and /invite are the
// paths of the server's emailed links (LLD-02 §6).
//
// The browser phone's provider wraps the whole tree, under the session
// provider, so it outlives the RequireSession redirect and the tenant
// choice and can end the phone when the session or tenant changes
// (console-review-fixes design 7). SIP.js still loads only on Connect.
const appRoutes: RouteObject[] = [
  { path: "/sign-in", element: <SignInPage /> },
  { path: "/signup", element: <SignUpPage /> },
  { path: "/select-tenant", element: <SelectTenantPage /> },
  { path: "/forgot-password", element: <ForgotPasswordPage /> },
  { path: "/auth/google", element: <GoogleCallbackPage /> },
  { path: "/trial-ended", element: <TrialEndedPage /> },
  { path: "/reset", element: <ResetPasswordPage purpose="reset" /> },
  { path: "/invite", element: <ResetPasswordPage purpose="invite" /> },
  {
    element: (
      <RequireSession>
        <CallSessionProvider>
          <AppShell
            tenant={<TenantIndicator />}
            licence={<LicenceIndicator />}
            notice={
              <>
                <SessionExpiryNotice />
                <TrialBanner />
                <SignUpNotice />
              </>
            }
            callAction={<NewCallAction />}
            callBar={<CallSessionBar />}
            phoneAction={<PhoneIndicator />}
            phoneCall={<InCallIndicator />}
          />
        </CallSessionProvider>
      </RequireSession>
    ),
    children: [
      { index: true, element: <OverviewPage /> },
      { path: "licence", element: <LicencePage /> },
      { path: "settings/signup", element: <SignUpSettingsPage /> },
      { path: "trials", element: <TrialsPage /> },
      { path: "agent", element: <AgentPage /> },
      { path: "users", element: <UsersPage /> },
      {
        path: "extensions",
        element: (
          <RequireLicence area="Extensions">
            <ExtensionsPage />
          </RequireLicence>
        ),
      },
      {
        path: "trunks",
        element: (
          <RequireLicence area="Trunks and routes">
            <TrunksRoutesPage />
          </RequireLicence>
        ),
      },
      {
        path: "flows",
        element: (
          <RequireLicence area="Call flows">
            <FlowsPage />
          </RequireLicence>
        ),
      },
      {
        path: "queues",
        element: (
          <RequireLicence area="Queues">
            <QueuesPage />
          </RequireLicence>
        ),
      },
      {
        path: "schedules",
        element: (
          <RequireLicence area="Schedules">
            <SchedulesPage />
          </RequireLicence>
        ),
      },
      {
        path: "voicemail",
        element: (
          <RequireLicence area="Voicemail">
            <VoicemailPage />
          </RequireLicence>
        ),
      },
      {
        path: "voicemail/:id",
        element: (
          <RequireLicence area="Voicemail">
            <VoicemailMessagePage />
          </RequireLicence>
        ),
      },
      {
        path: "reports",
        element: (
          <RequireLicence area="Reports">
            <ReportsPage />
          </RequireLicence>
        ),
      },
      {
        path: "calls",
        element: (
          <RequireLicence area="Call history">
            <CallsPage />
          </RequireLicence>
        ),
      },
      {
        path: "phone",
        element: (
          <RequireLicence area="Browser phone">
            <PhonePage />
          </RequireLicence>
        ),
      },
      { path: "account", element: <AccountPage /> },
      { path: "*", element: <NotFound /> },
    ],
  },
];

export const routes: RouteObject[] = [
  {
    element: (
      <SoftphoneProvider>
        <Outlet />
      </SoftphoneProvider>
    ),
    children: appRoutes,
  },
];
