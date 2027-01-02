// Primary navigation for the Phase A console (CONSOLE-DESIGN "Navigation
// rules", HLD-19 §5): the five workflow screens. Licence is reached from
// the top bar's status pill, not from here (owner decision, 2026-10-12);
// Account is a utility link. No dormant entries for Phase B work.
export interface NavItem {
  path: string;
  label: string;
  // adminOnly hides the entry from members who cannot administer the tenant
  // (console-review-fixes design decision 6).
  adminOnly?: boolean;
  // agentOnly hides the entry from members with no agent profile
  // (pbx-queues 1.6: GetMyAgent succeeds only for an agent).
  agentOnly?: boolean;
  // queueReaders hides the entry from members who may not read queues
  // (pbx-queues 2.6: administrators and supervisors).
  queueReaders?: boolean;
  // peopleReaders hides the entry from members without principal.read
  // (pbx-queues 6.2: administrators and supervisors).
  peopleReaders?: boolean;
  // configReaders hides the entry from members without extension.read,
  // trunk.read and route.read (pbx-queues 6.2: administrators only).
  configReaders?: boolean;
  // voicemail offers the entry to administrators and to members with
  // pbx.self.voicemail who own an extension (pbx-voicemail design D10).
  voicemail?: boolean;
  // platformOnly shows the entry to platform administrators only
  // (installation-wide settings such as self sign-up, D-111).
  platformOnly?: boolean;
}

export const primaryNav: NavItem[] = [
  { path: "/", label: "Overview" },
  { path: "/agent", label: "Agent", agentOnly: true },
  { path: "/users", label: "Users", peopleReaders: true },
  { path: "/extensions", label: "Extensions", configReaders: true },
  { path: "/trunks", label: "Trunks & routes", configReaders: true },
  { path: "/flows", label: "Call flows", adminOnly: true },
  { path: "/queues", label: "Queues", queueReaders: true },
  { path: "/schedules", label: "Schedules", adminOnly: true },
  { path: "/voicemail", label: "Voicemail", voicemail: true },
  { path: "/calls", label: "Call history" },
  { path: "/reports", label: "Reports" },
  { path: "/trials", label: "Trials", platformOnly: true },
  { path: "/settings/signup", label: "Sign-up settings", platformOnly: true },
];

