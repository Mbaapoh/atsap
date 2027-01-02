import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { agentHandlers } from "../api/mocks/agent";
import { queueHandlers } from "../api/mocks/queue";
import { voicemailHandlers } from "../api/mocks/voicemail";
import { signUpHandlers } from "../api/mocks/signup";
import { trialHandlers } from "../api/mocks/trial";
import { userHandlers } from "../api/mocks/users";
import { googleLinkHandlers } from "../api/mocks/googleLink";

// LICENCE_STATUS_URL is the call the shell makes on every page (the
// top-bar licence pill).
export const LICENCE_STATUS_URL = "http://localhost:3000/atsapbx.v1.LicensingService/GetLicenseStatus";

// validLicence is a licence in force; tests about other conditions
// override the handler with server.use().
export const validLicence = {
  state: "LICENSE_STATE_VALID",
  edition: "standard",
  channels: 16,
  channelsInUse: 2,
  condition: "LICENSE_CONDITION_VALID",
  tier: "LICENSE_TIER_COMMERCIAL",
  capacity: "CAPACITY_LEVEL_NORMAL",
};

// Component tests intercept HTTP in Node (MSW's server-side interception,
// not a browser service worker). Unhandled requests fail the test, so no
// test can quietly reach a real network. The one default handler is the
// licence status every signed-in page reads.
const api = (procedure: string) => `http://localhost:3000/atsapbx.v1.${procedure}`;

// The overview's reads default to an empty tenant: no other users, no
// extensions, trunks, routes or calls.
export const GET_CALL_URL = api("TelephonyService/GetCall");
export const OVERVIEW_URLS = {
  principals: api("IdentityService/ListPrincipals"),
  extensions: api("PbxService/ListExtensions"),
  trunks: api("PbxService/ListTrunks"),
  routes: api("PbxService/ListRoutes"),
  calls: api("TelephonyService/ListCalls"),
};

export const PLACE_CALL_URL = api("PbxService/PlaceCall");
export const HANGUP_CALL_URL = api("PbxService/HangupCall");
export const REGISTRAR_URL = api("PbxService/GetSipRegistrar");
export const SIGN_IN_OPTIONS_URL = api("AuthService/GetSignInOptions");
export const BEGIN_GOOGLE_SIGN_IN_URL = api("AuthService/BeginGoogleSignIn");
export const COMPLETE_GOOGLE_SIGN_IN_URL = api("AuthService/CompleteGoogleSignIn");
export const BEGIN_GOOGLE_LINK_URL = api("AuthService/BeginGoogleLink");
export const COMPLETE_GOOGLE_LINK_URL = api("AuthService/CompleteGoogleLink");
export const INBOUND_URL = api("PbxService/ListInboundNumbers");
export const EMERGENCY_URL = api("PbxService/GetEmergencyProfile");
export const OUTBOUND_POLICY_URL = api("PbxService/GetOutboundPolicy");
export const UPDATE_OUTBOUND_POLICY_URL = api("PbxService/UpdateOutboundPolicy");
export const RESUME_OUTBOUND_URL = api("PbxService/ResumeOutbound");
// The Schedules page's reads (pbx-ivr-flow-graph 2.4) default to a tenant on
// UTC with no schedules.
export const LIST_SCHEDULES_URL = api("PbxService/ListSchedules");
export const TENANT_TIME_ZONE_URL = api("IdentityService/GetTenantTimeZone");

export const server = setupServer(
  http.post(LICENCE_STATUS_URL, () => HttpResponse.json({ status: validLicence })),
  http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{}] })),
  http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({})),
  http.post(OVERVIEW_URLS.trunks, () => HttpResponse.json({})),
  http.post(OVERVIEW_URLS.routes, () => HttpResponse.json({})),
  http.post(OVERVIEW_URLS.calls, () => HttpResponse.json({})),
  http.post(GET_CALL_URL, () => HttpResponse.json({ callId: "c0", state: "Presenting", participants: [{ role: "CALLER", state: "Invited" }] })),
  http.post(INBOUND_URL, () => HttpResponse.json({})),
  http.post(EMERGENCY_URL, () => HttpResponse.json({ countryCode: "CM", countrySet: true, inCatalogue: true, numbers: [{ number: "112", builtIn: true }] })),
  http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy: { dailySpendCapMicros: "0", monthlySpendCapMicros: "0", blockedPrefixes: [], anomalyCallThreshold: 20, anomalyWindowSeconds: 600, businessStartMinute: 480, businessEndMinute: 1080, suspended: false } })),
  http.post(REGISTRAR_URL, () => HttpResponse.json({ configured: true, host: "localhost", port: 5060, transport: "udp", webrtcUrl: "ws://localhost:8088/ws", iceServers: [] })),
  http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({ googleEnabled: false })),
  // The Queues screen reads the tenant's call flows for its destination picker.
  http.post(api("PbxService/ListFlows"), () => HttpResponse.json({})),
  http.post(LIST_SCHEDULES_URL, () => HttpResponse.json({})),
  http.post(TENANT_TIME_ZONE_URL, () => HttpResponse.json({ timeZone: "UTC" })),
  // The agent contract (pbx-queues 1.2c), typed by the generated client.
  ...agentHandlers,
  // The queue and member contract (pbx-queues 2.0c), typed the same way.
  ...queueHandlers,
  // The mailbox, PIN and settings contract (pbx-voicemail 1.0c).
  ...voicemailHandlers,
  // The sign-up and sign-up settings contract (self-signup-google 1.2c).
  ...signUpHandlers,
  // The trial administration contract (self-signup-google 3.0c).
  ...trialHandlers,
  // Add user with its invitation outcome (fix/identity-mail-secret-gaps).
  ...userHandlers,
  // The Google link state and unlink contract (fix/account-google-link):
  // no link by default.
  ...googleLinkHandlers,
);
